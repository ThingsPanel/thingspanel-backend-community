package servicecredential

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt"
	"github.com/redis/go-redis/v9"
)

const netatmoPolicyFixture = `{"origin":"https://panel.example.test","entries":[{"tenant_id":"tenant-a","access_id":"a","station_id":"aa:bb:cc:dd:ee:ff","client_id":"fixture-app","client_secret":"fixture-secret"},{"tenant_id":"tenant-b","access_id":"b","station_id":"aa:bb:cc:dd:ee:01","client_id":"fixture-app-b","client_secret":"fixture-secret-b"}]}`

func TestNetatmoPolicyStrict(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.json")
	if e := os.WriteFile(path, []byte(netatmoPolicyFixture), 0600); e != nil {
		t.Fatal(e)
	}
	p, e := loadNetatmoPolicy(path)
	if e != nil || len(p.entries) != 2 {
		t.Fatal("policy load")
	}
	if b, e := json.Marshal(p); e == nil || b != nil || strings.Contains(fmt.Sprintf("%#v", p), "fixture-secret") {
		t.Fatal("secret leaked")
	}
	if _, _, e = p.resolve(fixtureOwner("tenant-b"), "a"); e == nil {
		t.Fatal("wrong tenant resolved")
	}
	for _, raw := range []string{strings.Replace(netatmoPolicyFixture, "https://", "http://", 1), strings.Replace(netatmoPolicyFixture, "https://panel.example.test", "https://panel.example.test/anything", 1), strings.Replace(netatmoPolicyFixture, "\"origin\":", "\"origin\":\"https://evil.test\",\"origin\":", 1), strings.Replace(netatmoPolicyFixture, "\"tenant_id\":\"tenant-a\"", "\"tenant_id\":\"tenant-a\",\"extra\":true", 1), strings.Replace(netatmoPolicyFixture, "\"access_id\":\"b\"", "\"access_id\":\"a\"", 1), strings.Replace(netatmoPolicyFixture, "aa:bb:cc:dd:ee:ff", "not-a-station", 1)} {
		if p, e := parseNetatmoPolicy([]byte(raw)); e == nil || p != nil {
			t.Fatal("malformed mapping accepted")
		}
	}
	if e = os.Chmod(path, 0644); e != nil {
		t.Fatal(e)
	}
	if _, e = loadNetatmoPolicy(path); e == nil {
		t.Fatal("world-readable file accepted")
	}
	if e = os.Chmod(path, 0400); e != nil {
		t.Fatal(e)
	}
	link := filepath.Join(filepath.Dir(path), "link")
	if e = os.Symlink(path, link); e != nil {
		t.Fatal(e)
	}
	if _, e = loadNetatmoPolicy(link); e == nil {
		t.Fatal("symlink accepted")
	}
}

func TestNetatmoBrowserHTTPPG(t *testing.T) {
	dsn := os.Getenv("TP_NETATMO_HTTP_TEST_PG_DSN")
	addr := os.Getenv("TP_BROWSER_SESSION_TEST_REDIS")
	if dsn == "" || addr == "" {
		t.Skip("dedicated PG+Redis needed")
	}
	if !strings.Contains(dsn, "host=127.0.0.1") || !strings.Contains(dsn, "dbname=netatmo_http_fixture") || addr != "127.0.0.1:6379" {
		t.Fatal("fixture only")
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
	exec := func(q string) {
		t.Helper()
		if _, e := db.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	exec("INSERT INTO service_plugins(id,name,service_identifier,service_type,create_at,update_at) VALUES('p','netatmo-http','netatmo-weather',2,now(),now())")
	exec("INSERT INTO service_access(id,name,service_plugin_id,voucher,tenant_id,create_at,update_at) VALUES('a','fixture','p','stable-reference','tenant-a',now(),now()),('b','fixture2','p','foreign-reference','tenant-b',now(),now())")
	seedOwnerFixture(t, db, "netatmo-weather")
	exec("INSERT INTO plugin_runtime_identities(instance_id,plugin_instance,service_identifier,tenant_id,generation,secret_sha256,expires_at) VALUES('pri_fixture','netatmo-weather','netatmo-weather','',1,repeat('a',64),now()+interval '10 minutes')")
	r := redis.NewClient(&redis.Options{Addr: addr, DB: 8})
	defer r.Close()
	if n, e := r.DBSize(ctx).Result(); e != nil || n != 0 {
		t.Fatal("fresh Redis DB needed")
	}
	key := []byte(strings.Repeat("x", 32))
	sign := func(ownerID, tenant, jti string) string {
		t.Helper()
		c := browserClaims{ID: ownerID, TenantID: tenant, Authority: "TENANT_ADMIN", AuthVersion: 0, StandardClaims: jwt.StandardClaims{Id: jti, ExpiresAt: time.Now().Add(time.Hour).Unix()}}
		s, e := jwt.NewWithClaims(jwt.SigningMethodHS256, c).SignedString(key)
		if e != nil {
			t.Fatal(e)
		}
		if e = r.Set(ctx, s, "1", time.Minute).Err(); e != nil {
			t.Fatal(e)
		}
		return s
	}
	owner := sign("owner-a", "tenant-a", "native-a")
	other := sign("owner-b", "tenant-b", "native-b")
	otherSession := sign("owner-a", "tenant-a", "native-a-2")
	p, e := parseNetatmoPolicy([]byte(netatmoPolicyFixture))
	if e != nil {
		t.Fatal(e)
	}
	var keys fixtureKeys
	if _, e = rand.Read(keys.key[:]); e != nil {
		t.Fatal(e)
	}
	g := NewGrantStore(db)
	a := browserAuthorization{NewBrowserSessionVerifier(db, r, key), g}
	handler := newNetatmoBrowserHTTP(a, p, keys)
	if handler == nil {
		t.Fatal("missing HTTP adapter")
	}
	var tokenCalls atomic.Int32
	var bad atomic.Bool
	provider := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/oauth2/token" {
			tokenCalls.Add(1)
			if req.Method != "POST" || req.ParseForm() != nil || req.Form.Get("client_secret") != "fixture-secret" || req.Form.Get("client_id") != "fixture-app" || req.Form.Get("code") != "fixture-code" || req.Form.Get("scope") != "read_station" {
				bad.Store(true)
				w.WriteHeader(400)
				return
			}
			fmt.Fprint(w, `{"access_token":"fixture-a-token","refresh_token":"fixture-a-refresh","expires_in":10800,"scope":["read_station"]}`)
			return
		}
		if req.URL.Path == "/api/getstationsdata" {
			if req.URL.Query().Get("device_id") != "aa:bb:cc:dd:ee:ff" || req.Header.Get("Authorization") != "Bearer fixture-a-token" {
				bad.Store(true)
				w.WriteHeader(400)
				return
			}
			fmt.Fprint(w, `{"status":"ok","body":{"devices":[{"_id":"aa:bb:cc:dd:ee:ff","type":"NAMain","read_only":false}]}}`)
			return
		}
		bad.Store(true)
		w.WriteHeader(404)
	}))
	defer provider.Close()
	client := provider.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	// Swap only the fixed vendor transport in the disposable fixture, retain actual adapter and native session checks.
	handler.complete = func(c context.Context, k KeyProvider, token, access, station, state, code string, app netatmoApp) error {
		own, session, e := a.verifier.live(c, token)
		if e != nil {
			return e
		}
		return g.finishNetatmoConnectChecked(c, k, own, session, access, station, state, code, app, client, provider.URL+"/oauth2/token", provider.URL+"/api/getstationsdata", time.Now, func(cx context.Context) error {
			o, s, e := a.verifier.live(cx, token)
			if e != nil || o != own || s != session {
				return ErrDenied
			}
			return nil
		})
	}
	server := httptest.NewTLSServer(handler)
	defer server.Close()
	hc := server.Client()
	call := func(method, path, raw, token, origin, site string, extra bool) (int, string) {
		t.Helper()
		req, e := http.NewRequest(method, server.URL+path, strings.NewReader(raw))
		if e != nil {
			t.Fatal(e)
		}
		req.Header.Set("Origin", origin)
		req.Header.Set("Sec-Fetch-Site", site)
		req.Header.Set("x-token", token)
		req.Header.Set("Content-Type", "application/json")
		if extra {
			req.Header.Set("x-api-key", "unexpected")
		}
		resp, e := hc.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		defer resp.Body.Close()
		var x json.RawMessage
		if e = json.NewDecoder(resp.Body).Decode(&x); e != nil {
			t.Fatal(e)
		}
		if resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get("Referrer-Policy") != "no-referrer" || resp.Header.Get("Access-Control-Allow-Origin") != "" {
			t.Fatal("HTTP privacy headers")
		}
		body := string(x)
		for _, s := range []string{"fixture-secret", "fixture-a-token", "fixture-a-refresh", owner, other, otherSession} {
			if strings.Contains(body, s) {
				t.Fatal("secret leaked")
			}
		}
		return resp.StatusCode, body
	}
	for _, test := range []struct {
		method, path, raw, token, origin, site string
		extra                                  bool
		want                                   int
	}{
		{"POST", netatmoStartPath, `{"access_id":"a"}`, owner, "https://evil.test", "cross-site", false, 403},
		{"POST", netatmoStartPath, `{"access_id":"a"}`, owner, p.origin, "same-site", false, 403},
		{"POST", netatmoStartPath, `{"access_id":"a"}`, owner, p.origin, "same-origin", true, 403},
		{"POST", netatmoStartPath, `{"access_id":"a","station":"forged"}`, owner, p.origin, "same-origin", false, 400},
		{"POST", netatmoStartPath, `{"access_id":"a","access_id":"b"}`, owner, p.origin, "same-origin", false, 400},
		{"POST", netatmoStartPath, `{"access_id":"a"}`, other, p.origin, "same-origin", false, 403},
		{"GET", netatmoStartPath, `{"access_id":"a"}`, owner, p.origin, "same-origin", false, 403},
	} {
		if status, _ := call(test.method, test.path, test.raw, test.token, test.origin, test.site, test.extra); status != test.want {
			t.Fatalf("status %d want %d", status, test.want)
		}
	}
	if status, body := call("POST", netatmoStatusPath, `{"access_id":"a"}`, owner, p.origin, "same-origin", false); status != 200 || !strings.Contains(body, "not_connected") {
		t.Fatal("initial status")
	}
	status, body := call("POST", netatmoStartPath, `{"access_id":"a"}`, owner, p.origin, "same-origin", false)
	if status != 200 {
		t.Fatal("initial Connect")
	}
	var result map[string]string
	if json.Unmarshal([]byte(body), &result) != nil {
		t.Fatal("invalid response")
	}
	u, e := url.Parse(result["authorize_url"])
	if e != nil || u.Host != "api.netatmo.com" || u.Query().Get("redirect_uri") != p.origin+netatmoReturnPath {
		t.Fatal("wrong redirect")
	}
	st := u.Query().Get("state")
	callback := fmt.Sprintf(`{"state":%q,"code":"fixture-code"}`, st)
	for _, tc := range []struct {
		body, token string
		want        int
	}{{callback, other, 403}, {callback, otherSession, 403}, {fmt.Sprintf(`{"state":%q,"code":"fixture-code","access_id":"b"}`, st), owner, 400}} {
		if status, _ = call("POST", netatmoFinishPath, tc.body, tc.token, p.origin, "same-origin", false); status != tc.want {
			t.Fatal("callback scope bypass")
		}
	}
	if tokenCalls.Load() != 0 {
		t.Fatal("unauthorized request reached provider")
	}
	if status, body = call("POST", netatmoFinishPath, callback, owner, p.origin, "same-origin", false); status != 200 || !strings.Contains(body, "authorized") {
		t.Fatal("valid return failed")
	}
	if status, _ = call("POST", netatmoFinishPath, callback, owner, p.origin, "same-origin", false); status != 403 || tokenCalls.Load() != 1 || bad.Load() {
		t.Fatal("return replay or wrong provider scope")
	}
	if status, body = call("POST", netatmoStatusPath, `{"access_id":"a"}`, owner, p.origin, "same-origin", false); status != 200 || !strings.Contains(body, "authorized") {
		t.Fatal("no authorized status")
	}
	t.Log("PASS actual TLS HTTP adapter + real PG/Redis + synthetic provider TLS; exact origin/token/policy, no client target/secret, callback state-derived and single use; no production routing")
}
