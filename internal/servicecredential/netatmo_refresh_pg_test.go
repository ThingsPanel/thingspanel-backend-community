package servicecredential

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	_ "github.com/jackc/pgx/v5/stdlib"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestNetatmoRefreshPG(t *testing.T) {
	dsn := os.Getenv("TP_NETATMO_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("fresh isolated DB required")
	}
	if !strings.Contains(dsn, "host=127.0.0.1") || !strings.Contains(dsn, "dbname=netatmo_fixture") {
		t.Fatal("fresh local netatmo_fixture only")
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
	for _, f := range []string{"testdata/official_service_access_prefix.sql", "testdata/private_credentials.candidate.sql"} {
		b, e := os.ReadFile(f)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = db.Exec(string(b)); e != nil {
			t.Fatal(e)
		}
	}
	for _, q := range []string{`INSERT INTO service_plugins(id,name,service_identifier,service_type,create_at,update_at) VALUES('plugin-a','fixture','netatmo-weather',2,now(),now())`, `INSERT INTO service_access(id,name,service_plugin_id,voucher,tenant_id,create_at,update_at) VALUES('access-a','fixture','plugin-a','non-secret-ref','tenant-a',now(),now())`} {
		if _, e = db.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	var keys fixtureKeys
	if _, e = rand.Read(keys.key[:]); e != nil {
		t.Fatal(e)
	}
	store := NewStore(db, keys)
	p := Scope{TenantID: "tenant-a", AccessID: "access-a", ServicePluginID: "plugin-a", ServiceIdentifier: "netatmo-weather", Kind: "netatmo_oauth_v1"}
	makePair := func(a, r string, expiry time.Time) []byte {
		b, _ := json.Marshal(netatmoPair{Access: a, Refresh: r, ExpiresAt: expiry, Scope: []string{"read_station"}})
		return b
	}
	if e = store.Provision(ctx, p, 0, makePair("fixture-access-old", "fixture-refresh-old", time.Now().Add(-time.Minute))); e != nil {
		t.Fatal(e)
	}
	var calls atomic.Int32
	var mode atomic.Int32
	var callbackErr atomic.Bool
	started, allow := make(chan struct{}), make(chan struct{})
	tls := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != "POST" || r.URL.Path != "/oauth2/token" || r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" || r.ParseForm() != nil || r.Form.Get("grant_type") != "refresh_token" || r.Form.Get("client_id") != "fixture-client" || r.Form.Get("client_secret") != "fixture-secret" || r.URL.RawQuery != "" {
			callbackErr.Store(true)
			w.WriteHeader(400)
			return
		}
		switch mode.Load() {
		case 1:
			w.WriteHeader(500)
			return
		case 2:
			_, _ = w.Write([]byte(`{"access_token":"fixture-access-z","refresh_token":"fixture-refresh-z","expires_in":10800,"scope":["read_station","other"]}`))
			return
		case 3:
			http.Redirect(w, r, "/forbidden", 307)
			return
		case 4:
			_, _ = w.Write([]byte(`{"access_token":"fixture-access-stale","refresh_token":"fixture-refresh-stale","expires_in":0,"scope":["read_station"]}`))
			return
		case 5:
			_, _ = w.Write([]byte(`{"access_token":"fixture-access-old","refresh_token":"fixture-refresh-old","expires_in":10800,"scope":["read_station"]}`))
			return
		case 6:
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				conn.Close()
			}
			return
		case 7:
			close(started)
			<-allow
		}
		if r.Form.Get("refresh_token") != "fixture-refresh-old" {
			callbackErr.Store(true)
			w.WriteHeader(400)
			return
		}
		_, _ = w.Write([]byte(`{"access_token":"fixture-access-new","refresh_token":"fixture-refresh-new","expires_in":10800,"scope":["read_station"]}`))
	}))
	defer tls.Close()
	cl := tls.Client()
	cl.Timeout = 2 * time.Second
	cl.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	run := func() error {
		return refreshNetatmoWith(ctx, db, keys, p, "fixture-client", "fixture-secret", cl, tls.URL+"/oauth2/token", time.Now)
	}
	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make(chan error, 16)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); <-start; errs <- run() }()
	}
	close(start)
	wg.Wait()
	close(errs)
	for e := range errs {
		if e != nil && !errors.Is(e, ErrConflict) {
			t.Fatal("unexpected result class")
		}
	}
	if calls.Load() != 1 || callbackErr.Load() {
		t.Fatal("single claim/provider form failed")
	}
	raw, rev, e := store.ReadReady(ctx, p)
	var got netatmoPair
	if e != nil || rev != 2 || json.Unmarshal(raw, &got) != nil || got.Refresh != "fixture-refresh-new" || got.Access != "fixture-access-new" || !got.ExpiresAt.After(time.Now().Add(time.Hour)) {
		t.Fatal("atomic pair expiry failed")
	}
	if e = run(); e != nil || calls.Load() != 1 {
		t.Fatal("unexpired triggered refresh")
	}
	for i := int32(1); i <= 6; i++ {
		if e = store.Provision(ctx, p, rev, makePair("fixture-access-old", "fixture-refresh-old", time.Now().Add(-time.Minute))); e != nil {
			t.Fatal("fixture provision")
		}
		rev++
		mode.Store(i)
		before := calls.Load()
		if e = run(); !errors.Is(e, errGrantReauthorization) {
			t.Fatal("expected reauthorization")
		}
		if calls.Load() != before+1 {
			t.Fatal("unexpected provider calls")
		}
		rev++
		if _, _, e = store.ReadReady(ctx, p); e == nil {
			t.Fatal("old secret still usable")
		}
		if e = run(); e == nil || calls.Load() != before+1 {
			t.Fatal("automatic retry")
		}
		var state string
		var ciphertextNull bool
		var count int64
		if e = db.QueryRow(`SELECT state,ciphertext IS NULL,revision FROM service_access_credentials WHERE access_id='access-a'`).Scan(&state, &ciphertextNull, &count); e != nil || state != "reauthorize" || !ciphertextNull || count != rev {
			t.Fatal("durable uncertainty failed")
		}
	}
	// Owner revocation during the real TLS request must fence late response and leave revoked.
	if e = store.Provision(ctx, p, rev, makePair("fixture-access-old", "fixture-refresh-old", time.Now().Add(-time.Minute))); e != nil {
		t.Fatal(e)
	}
	rev++
	mode.Store(7)
	done := make(chan error, 1)
	go func() { done <- run() }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		close(allow)
		t.Fatal("no refresh request")
	}
	if e = store.Revoke(ctx, p, rev); e != nil {
		close(allow)
		t.Fatal(e)
	}
	close(allow)
	if e = <-done; !errors.Is(e, errGrantReauthorization) {
		t.Fatal("late refresh did not fail")
	}
	var state string
	var null bool
	if e = db.QueryRow("SELECT state,ciphertext IS NULL FROM service_access_credentials WHERE access_id='access-a'").Scan(&state, &null); e != nil || state != "revoked" || !null {
		t.Fatal("revocation resurrected")
	}
	t.Log("PASS real PG durable atomic rotation + expiry and 16 contenders single HTTPS request; HTTP500, scope change, redirect, expiry, unrotated token, lost response denied, no retry; revoke mid-request preserved")
}
