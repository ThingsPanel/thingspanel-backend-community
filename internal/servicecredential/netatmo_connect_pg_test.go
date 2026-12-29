package servicecredential

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestNetatmoConnectPG(t *testing.T) {
	dsn := os.Getenv("TP_NETATMO_CONNECT_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("fresh isolated PG required")
	}
	if !strings.Contains(dsn, "host=127.0.0.1") || !strings.Contains(dsn, "dbname=netatmo_connect_fixture") {
		t.Fatal("fresh fixture only")
	}
	db, e := sql.Open("pgx", dsn)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	ctx := context.Background()
	var occupied bool
	if e = db.QueryRow("SELECT EXISTS(SELECT 1 FROM pg_tables WHERE schemaname='public')").Scan(&occupied); e != nil || occupied {
		t.Fatal("fresh DB required")
	}
	for _, f := range []string{"official_service_access_prefix.sql", "private_credentials.candidate.sql", "official_runtime_identity.sql", "private_grants.candidate.sql", "official_owner_scope.sql", "private_netatmo_connect.candidate.sql"} {
		b, e := os.ReadFile("testdata/" + f)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = db.Exec(string(b)); e != nil {
			t.Fatal(e)
		}
	}
	exec := func(q string, a ...any) {
		t.Helper()
		if _, e := db.Exec(q, a...); e != nil {
			t.Fatal(e)
		}
	}
	exec("INSERT INTO service_plugins(id,name,service_identifier,service_type,create_at,update_at) VALUES('p','netatmo-fixture','netatmo-weather',2,now(),now())")
	exec("INSERT INTO service_access(id,name,service_plugin_id,voucher,tenant_id,create_at,update_at) VALUES('a','fixture','p','stable-nonsecret-reference','tenant-a',now(),now()),('b','fixture2','p','foreign-reference','tenant-b',now(),now())")
	seedOwnerFixture(t, db, "netatmo-weather")
	exec("INSERT INTO plugin_runtime_identities(instance_id,plugin_instance,service_identifier,tenant_id,generation,secret_sha256,expires_at) VALUES('pri_fixture','netatmo-weather','netatmo-weather','',1,repeat('a',64),now()+interval '10 minutes')")
	// Synthetic existing device/history linkage demonstrates that initial consent
	// and Reconnect update credentials alone, not the platform access identity.
	exec("CREATE TABLE fixture_device_history(access_id varchar(36) REFERENCES service_access(id), value integer)")
	exec("INSERT INTO fixture_device_history VALUES('a',123)")
	var keys fixtureKeys
	if _, e = rand.Read(keys.key[:]); e != nil {
		t.Fatal(e)
	}
	g := NewGrantStore(db)
	owner := fixtureOwner("tenant-a")
	scope := Scope{"tenant-a", "a", "p", "netatmo-weather", "netatmo_oauth_v1"}
	app := netatmoApp{"fixture-client", "fixture-private-secret", "https://thingspanel.test" + netatmoReturnPath}
	const session = "fixture-native-session-11111111"
	const station = "aa:bb:cc:dd:ee:ff"
	var tokenCalls, stationCalls atomic.Int32
	var mode atomic.Int32
	var wrong atomic.Bool
	var sessionLive atomic.Bool
	sessionLive.Store(true)
	started, allow := make(chan struct{}), make(chan struct{})
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth2/token":
			tokenCalls.Add(1)
			if r.Method != "POST" || r.ParseForm() != nil || r.Form.Get("grant_type") != "authorization_code" || r.Form.Get("client_id") != app.ClientID || r.Form.Get("client_secret") != app.ClientSecret || r.Form.Get("redirect_uri") != app.RedirectURI || r.Form.Get("scope") != "read_station" || r.Form.Get("code") != "fixture-code" || r.URL.RawQuery != "" {
				wrong.Store(true)
				w.WriteHeader(400)
				return
			}
			switch mode.Load() {
			case 1:
				w.WriteHeader(500)
				return
			case 2:
				close(started)
				<-allow
			case 4:
				http.Redirect(w, r, "/unexpected", http.StatusTemporaryRedirect)
				return
			}
			fmt.Fprintf(w, `{"access_token":"access-%d","refresh_token":"refresh-%d","expires_in":10800,"scope":["read_station"]}`, tokenCalls.Load(), tokenCalls.Load())
		case "/api/getstationsdata":
			stationCalls.Add(1)
			if r.Method != "GET" || r.URL.Query().Get("device_id") != station || r.URL.Query().Get("get_favorites") != "false" || !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer access-") {
				wrong.Store(true)
				w.WriteHeader(400)
				return
			}
			if mode.Load() == 3 {
				fmt.Fprint(w, `{"status":"ok","body":{"devices":[{"_id":"aa:bb:cc:dd:ee:ff","type":"NAMain","read_only":true}]}}`)
				return
			}
			fmt.Fprint(w, `{"status":"ok","body":{"devices":[{"_id":"aa:bb:cc:dd:ee:ff","type":"NAMain","read_only":false,"favorite":false}]}}`)
		default:
			wrong.Store(true)
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	h := srv.Client()
	h.Timeout = 8 * time.Second
	h.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	begin := func() string {
		t.Helper()
		start, e := g.beginNetatmoConnect(ctx, owner, session, "a", station, app)
		if e != nil {
			t.Fatal(e)
		}
		u, e := url.Parse(start.location)
		if e != nil || u.Scheme != "https" || u.Host != "api.netatmo.com" || u.Path != "/oauth2/authorize" || u.Query().Get("scope") != "read_station" || u.Query().Get("response_type") != "code" || u.Query().Get("redirect_uri") != app.RedirectURI || strings.Contains(start.location, app.ClientSecret) {
			t.Fatal("unsafe authorization URL")
		}
		state := u.Query().Get("state")
		if len(state) != 64 {
			t.Fatal("invalid state")
		}
		var stored string
		if e = db.QueryRow("SELECT state_sha256 FROM service_access_netatmo_connect WHERE access_id='a'").Scan(&stored); e != nil || stored == state || stored != digestString(state) {
			t.Fatal("raw state persisted")
		}
		for _, v := range []any{start, &start, app, &app} {
			if b, e := json.Marshal(v); e == nil || b != nil {
				t.Fatal("serialized secret or URL")
			}
		}
		return state
	}
	finish := func(st string, o OwnerPrincipal, s, a, target string, ap netatmoApp) error {
		return g.finishNetatmoConnectChecked(ctx, keys, o, s, a, target, st, "fixture-code", ap, h, srv.URL+"/oauth2/token", srv.URL+"/api/getstationsdata", time.Now, func(context.Context) error {
			if !sessionLive.Load() {
				return ErrDenied
			}
			return nil
		})
	}
	current := func(state string) error { return finish(state, owner, session, "a", station, app) }
	assertStatus := func(want, action string, stale bool) {
		t.Helper()
		got, e := g.netatmoStatus(ctx, owner, "a", station)
		if e != nil || got.Status != want || got.Action != action || got.TelemetryMayBeStale != stale {
			t.Fatalf("status=%v error=%v", got, e)
		}
	}
	assertStatus("not_connected", "connect", true)
	if _, e := g.netatmoStatus(ctx, fixtureOwner("tenant-b"), "a", station); e == nil {
		t.Fatal("foreign status")
	}
	st1 := begin()
	assertStatus("connecting", "", true)
	st2 := begin()
	badApp := app
	badApp.ClientID = "other"
	for _, test := range []struct {
		state                   string
		o                       OwnerPrincipal
		session, access, target string
		app                     netatmoApp
	}{{st1, owner, session, "a", station, app}, {st2, fixtureOwner("tenant-b"), session, "a", station, app}, {st2, owner, "another-fixture-session-1234", "a", station, app}, {st2, owner, session, "b", station, app}, {st2, owner, session, "a", "aa:bb:cc:dd:ee:01", app}, {st2, owner, session, "a", station, badApp}} {
		if e = finish(test.state, test.o, test.session, test.access, test.target, test.app); e == nil {
			t.Fatal("foreign/stale callback permitted")
		}
	}
	sessionLive.Store(false)
	if e := current(st2); e == nil {
		t.Fatal("logout before exchange permitted")
	}
	sessionLive.Store(true)
	if tokenCalls.Load() != 0 {
		t.Fatal("unauthorized callback reached provider")
	}
	var successes atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if e := current(st2); e == nil {
				successes.Add(1)
			}
		}()
	}
	wg.Wait()
	if successes.Load() != 1 || tokenCalls.Load() != 1 || stationCalls.Load() != 1 || wrong.Load() {
		t.Fatal("expected exactly one browser authorization exchange")
	}
	n := NewStore(db, keys)
	body, rev, e := n.ReadReady(ctx, scope)
	if e != nil || rev != 1 || !strings.Contains(string(body), "refresh-1") {
		t.Fatal("durable token pair missing")
	}
	clear(body)
	assertStatus("authorized", "", false)
	if _, e = g.beginNetatmoConnect(ctx, owner, session, "a", station, app); e == nil {
		t.Fatal("healthy credential reconnect permitted")
	}
	// Simulate prior ambiguous refresh, use same access rather than recreating it.
	op, e := n.ClaimOAuth(ctx, scope, 1)
	if e != nil {
		t.Fatal(e)
	}
	// A fresh claim remains refreshing. An abandoned claim on this exact
	// authorized owner's status read is fenced without provider access/retry.
	assertStatus("refreshing", "", true)
	if _, e = db.Exec("UPDATE service_access_credentials SET claimed_at=clock_timestamp()-interval '3 minutes' WHERE access_id='a'"); e != nil {
		t.Fatal(e)
	}
	callsBefore := tokenCalls.Load()
	assertStatus("reauthorization_required", "reconnect", true)
	if tokenCalls.Load() != callsBefore {
		t.Fatal("status contacted vendor")
	}
	if e = n.MarkUncertain(ctx, scope, 1, op); e == nil {
		t.Fatal("old claim still mutable after owner status fenced")
	}

	if _, e = g.beginNetatmoConnect(ctx, owner, session, "a", "aa:bb:cc:dd:ee:01", app); e == nil {
		t.Fatal("Reconnect cannot change station")
	}
	mode.Store(1)
	st := begin()
	if e = current(st); !errors.Is(e, errConnectAgain) {
		t.Fatal("lost/failed provider result must reconnect")
	}
	assertStatus("reauthorization_required", "reconnect", true)
	before := tokenCalls.Load()
	if e = current(st); e == nil || tokenCalls.Load() != before {
		t.Fatal("code retried")
	}
	mode.Store(4)
	st = begin()
	if e = current(st); !errors.Is(e, errConnectAgain) || wrong.Load() {
		t.Fatal("redirect followed")
	}
	mode.Store(3)
	st = begin()
	if e = current(st); !errors.Is(e, errConnectAgain) {
		t.Fatal("guest station accepted")
	}
	if _, _, e = n.ReadReady(ctx, scope); e == nil {
		t.Fatal("guest credential persisted")
	}
	mode.Store(2)
	st = begin()
	done := make(chan error, 1)
	go func() { done <- current(st) }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("exchange did not start")
	}
	if _, e = g.beginNetatmoConnect(ctx, owner, session, "a", station, app); e == nil {
		close(allow)
		t.Fatal("parallel connect during exchange")
	}
	sessionLive.Store(false)
	close(allow)
	if e = <-done; !errors.Is(e, errConnectAgain) {
		t.Fatal("late revoked session result accepted")
	}
	if _, _, e = n.ReadReady(ctx, scope); e == nil {
		t.Fatal("late credential resurrected")
	}
	exec("UPDATE users SET auth_version=1 WHERE id='owner-a'")
	owner.AuthVersion = 1
	sessionLive.Store(true)
	mode.Store(0)
	st = begin()
	if e = current(st); e != nil {
		t.Fatal("fresh Reconnect failed", e)
	}
	body, rev, e = n.ReadReady(ctx, scope)
	if e != nil || rev != 3 || !strings.Contains(string(body), "refresh-") {
		t.Fatal("Reconnect pair not durably saved")
	}
	clear(body)
	assertStatus("authorized", "", false)
	// Explicit local disconnect while the vendor code exchange is still in
	// flight must fence it, even though the native session remains valid.
	policy := &netatmoPolicy{origin: "https://thingspanel.test", entries: map[string]netatmoPolicyEntry{
		policyKey(owner.TenantID, "a"): {TenantID: owner.TenantID, AccessID: "a", Station: station, ClientID: app.ClientID, ClientSecret: app.ClientSecret},
	}}
	if e = g.disconnectNetatmo(ctx, keys, owner, "a", policy, func(context.Context) bool { return true }); e != nil {
		t.Fatal(e)
	}
	assertStatus("reauthorization_required", "reconnect", true)
	started, allow = make(chan struct{}), make(chan struct{})
	mode.Store(2)
	newState := begin()
	done = make(chan error, 1)
	go func() { done <- current(newState) }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("disconnect exchange did not start")
	}
	if e = g.disconnectNetatmo(ctx, keys, owner, "a", policy, func(context.Context) bool { return true }); e != nil {
		close(allow)
		t.Fatal(e)
	}
	close(allow)
	if e = <-done; !errors.Is(e, errConnectAgain) {
		t.Fatal("late disconnect exchange accepted")
	}
	if _, _, e = n.ReadReady(ctx, scope); e == nil {
		t.Fatal("late tokens resurrected")
	}
	assertStatus("reauthorization_required", "reconnect", true)
	mode.Store(0)
	newState = begin()
	if e = current(newState); e != nil {
		t.Fatal("explicit reconnect after disconnect failed", e)
	}
	assertStatus("authorized", "", false)
	t.Log("PASS explicit disconnect fences in-flight OAuth exchange and reconnect preserves access/history")
	var count, val int
	var voucher string
	if e = db.QueryRow("SELECT count(*),max(value) FROM fixture_device_history WHERE access_id='a'").Scan(&count, &val); e != nil || count != 1 || val != 123 {
		t.Fatal("existing history not preserved")
	}
	if e = db.QueryRow("SELECT voucher FROM service_access WHERE id='a'").Scan(&voucher); e != nil || voucher != "stable-nonsecret-reference" {
		t.Fatal("access recreated or secret stored in voucher")
	}
	t.Log("PASS PG+TLS browser-only code, current owner/session and exact station, 12 concurrent one exchange; no secret URL, no replay/redirect/guest/late revoked session; Reconnect retains access/history")
}
