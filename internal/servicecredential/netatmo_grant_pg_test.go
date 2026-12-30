package servicecredential

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestNetatmoGrantPG(t *testing.T) {
	dsn := os.Getenv("TP_NETATMO_GRANT_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("fresh isolated PG required")
	}
	if !strings.Contains(dsn, "host=127.0.0.1") || !strings.Contains(dsn, "dbname=netatmo_grant_fixture") {
		t.Fatal("fresh local DB only")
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
	for _, f := range []string{"official_service_access_prefix.sql", "private_credentials.candidate.sql", "official_runtime_identity.sql", "private_grants.candidate.sql", "official_owner_scope.sql"} {
		b, e := os.ReadFile("testdata/" + f)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = db.Exec(string(b)); e != nil {
			t.Fatal(e)
		}
	}
	for _, q := range []string{
		"INSERT INTO service_plugins(id,name,service_identifier,service_type,create_at,update_at) VALUES('p','fixture','netatmo-weather',2,now(),now())",
		"INSERT INTO service_access(id,name,service_plugin_id,voucher,tenant_id,create_at,update_at) VALUES('a','fixture','p','ref','tenant-a',now(),now()),('b','fixture2','p','ref','tenant-b',now(),now())",
		"INSERT INTO plugin_runtime_identities(instance_id,plugin_instance,service_identifier,tenant_id,generation,secret_sha256,expires_at) VALUES('pri_fixture','netatmo-weather','netatmo-weather','',1,repeat('a',64),now()+interval '10 minutes')",
	} {
		if _, e = db.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	seedOwnerFixture(t, db, "netatmo-weather")
	var keys fixtureKeys
	if _, e = rand.Read(keys.key[:]); e != nil {
		t.Fatal(e)
	}
	s := Scope{"tenant-a", "a", "p", "netatmo-weather", "netatmo_oauth_v1"}
	other := Scope{"tenant-b", "b", "p", "netatmo-weather", "netatmo_oauth_v1"}
	id := RuntimeIdentity{"pri_fixture", "netatmo-weather", "netatmo-weather", "", 1}
	store := NewStore(db, keys)
	provision := func(p Scope, rev int64, expiry time.Time) {
		t.Helper()
		body, _ := json.Marshal(netatmoPair{"access-old", "refresh-old", expiry, []string{"read_station"}})
		if e := store.Provision(ctx, p, rev, body); e != nil {
			t.Fatal(e)
		}
	}
	provision(s, 0, time.Now().Add(-time.Minute))
	provision(other, 0, time.Now().Add(-time.Minute))
	var calls atomic.Int32
	var wrong atomic.Bool
	var mode atomic.Int32
	started, allow := make(chan struct{}), make(chan struct{})
	tls := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != "POST" || r.URL.Path != "/oauth2/token" || r.ParseForm() != nil || r.Form.Get("refresh_token") != "refresh-old" || r.Form.Get("client_id") != "client" || r.Form.Get("client_secret") != "secret" {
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
		}
		_, _ = w.Write([]byte(`{"access_token":"access-new","refresh_token":"refresh-new","expires_in":10800,"scope":["read_station"]}`))
	}))
	defer tls.Close()
	client := tls.Client()
	client.Timeout = 3 * time.Second
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	g := NewGrantStore(db)
	issue := func() string {
		t.Helper()
		issued, e := g.IssueForOwner(ctx, fixtureOwner(s.TenantID), s.AccessID, "read", 20*time.Second)
		if e != nil {
			t.Fatal(e)
		}
		if issued.Identity != id || issued.Scope != s {
			t.Fatal("unexpected resolved scope")
		}
		return issued.raw
	}
	use := func(raw string, p Scope, op string) (string, error) {
		return g.useNetatmoWith(ctx, keys, raw, id, p, op, "client", "secret", client, tls.URL+"/oauth2/token", time.Now)
	}
	raw := issue()
	if tok, e := use(raw, other, "read"); tok != "" || e == nil {
		t.Fatal("cross tenant")
	}
	if tok, e := use(raw, s, "discover"); tok != "" || e == nil {
		t.Fatal("wrong operation")
	}
	if tok, e := use(strings.Repeat("0", 64), s, "read"); tok != "" || e == nil {
		t.Fatal("unknown")
	}
	if calls.Load() != 0 {
		t.Fatal("unauthorized request reached provider")
	}
	// Multiple distinct valid grants, not just duplicate use of one handle.
	handles := make([]string, 16)
	handles[0] = raw
	for i := 1; i < len(handles); i++ {
		handles[i] = issue()
	}
	var wins atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	for _, handle := range handles {
		wg.Add(1)
		go func(h string) {
			defer wg.Done()
			<-start
			tok, e := use(h, s, "read")
			if tok != "" {
				t.Error("token on refresh phase")
			}
			if errors.Is(e, errNewGrantRequired) {
				wins.Add(1)
			} else if !errors.Is(e, ErrDenied) {
				t.Errorf("unexpected %v", e)
			}
		}(handle)
	}
	close(start)
	wg.Wait()
	if wins.Load() != 1 || calls.Load() != 1 || wrong.Load() {
		t.Fatal("refresh must execute only once")
	}
	for _, h := range handles {
		if tok, e := use(h, s, "read"); tok != "" || e == nil {
			t.Fatal("stale handle after refresh")
		}
	}
	fresh := issue()
	if tok, e := use(fresh, s, "read"); e != nil || tok != "access-new" {
		t.Fatal("fresh access token only")
	}
	if tok, e := use(fresh, s, "read"); tok != "" || e == nil || calls.Load() != 1 {
		t.Fatal("replay/fresh refresh")
	}
	// Failure after claim must not retry, even with another previously valid grant.
	provision(s, 2, time.Now().Add(-time.Minute))
	mode.Store(1)
	bad := issue()
	another := issue()
	if tok, e := use(bad, s, "read"); tok != "" || !errors.Is(e, errGrantReauthorization) {
		t.Fatal("failure result")
	}
	if tok, e := use(another, s, "read"); tok != "" || e == nil || calls.Load() != 2 {
		t.Fatal("retry after ambiguous")
	}
	if _, e = g.IssueForOwner(ctx, fixtureOwner(s.TenantID), s.AccessID, "read", time.Second); e == nil {
		t.Fatal("reauth must require new enrollment")
	}
	// Revoke while provider runs: never emit a token or revive credential.
	provision(s, 4, time.Now().Add(-time.Minute))
	mode.Store(2)
	inflight := issue()
	done := make(chan error, 1)
	go func() {
		tok, e := use(inflight, s, "read")
		if tok != "" {
			t.Error("token on in-flight refresh")
		}
		done <- e
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("no provider start")
	}
	if e = store.Revoke(ctx, s, 5); e != nil {
		close(allow)
		t.Fatal(e)
	}
	close(allow)
	if e = <-done; !errors.Is(e, errGrantReauthorization) {
		t.Fatal("revocation fence")
	}
	if _, _, e = store.ReadReady(ctx, s); e == nil {
		t.Fatal("revived")
	}
	t.Log("PASS PG+TLS: wrong grants no provider; 16 distinct grants one refresh; stale/replay denied; fresh grant only access token; failure no retry; revoke during provider fenced")
}
