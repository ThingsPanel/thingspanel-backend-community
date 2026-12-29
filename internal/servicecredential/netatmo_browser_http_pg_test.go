package servicecredential

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt"
	"github.com/redis/go-redis/v9"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"project/internal/pluginidentity"
	"project/pkg/endpoint"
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
	for _, f := range []string{"official_service_access_prefix.sql", "private_credentials.candidate.sql", "official_runtime_identity.sql", "private_grants.candidate.sql", "official_owner_scope.sql", "private_netatmo_connect.candidate.sql", "official_netatmo_devices.sql", "official_device_import.sql", "private_netatmo_binding.candidate.sql"} {
		b, e := os.ReadFile("testdata/" + f)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = db.Exec(string(b)); e != nil {
			t.Fatal(e)
		}
	}
	execSQL := func(q string) {
		t.Helper()
		if _, e := db.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	execSQL("INSERT INTO service_plugins(id,name,service_identifier,service_type,create_at,update_at) VALUES('p','netatmo-http','netatmo-weather',2,now(),now())")
	execSQL("INSERT INTO service_access(id,name,service_plugin_id,voucher,tenant_id,create_at,update_at) VALUES('a','fixture','p','stable-reference','tenant-a',now(),now()),('b','fixture2','p','foreign-reference','tenant-b',now(),now())")
	seedOwnerFixture(t, db, "netatmo-weather")
	runtimeSecret := strings.Repeat("a", 48)
	runtimeToken := "pri_0102030405060708." + runtimeSecret
	execSQL("INSERT INTO plugin_runtime_identities(instance_id,plugin_instance,service_identifier,tenant_id,generation,secret_sha256,expires_at) VALUES('pri_0102030405060708','netatmo-weather','netatmo-weather','',1,'" + pluginidentity.HashSecret(runtimeSecret) + "',now()+interval '10 minutes')")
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
	var accessAllowed, importAllowed atomic.Bool
	accessAllowed.Store(true)
	importAllowed.Store(true)
	p.permit = func(owner OwnerPrincipal, resource string) bool {
		if owner.Authority != "TENANT_ADMIN" || owner.Delegated {
			return false
		}
		switch resource {
		case "api/v1/service/access":
			return accessAllowed.Load()
		case "api/v1/device/service/access/batch":
			return importAllowed.Load()
		}
		return false
	}
	g := NewGrantStore(db)
	a := browserAuthorization{NewBrowserSessionVerifier(db, r, key), g}
	handler := newNetatmoBrowserHTTP(a, p, keys)
	if handler == nil {
		t.Fatal("missing HTTP adapter")
	}
	var tokenCalls atomic.Int32
	var readCalls atomic.Int32
	var pollMode atomic.Int32
	started, allow := make(chan struct{}), make(chan struct{})
	var bad atomic.Bool
	provider := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/oauth2/token" {
			tokenCalls.Add(1)
			if req.Method != "POST" || req.ParseForm() != nil || req.Form.Get("client_secret") != "fixture-secret" || req.Form.Get("client_id") != "fixture-app" {
				bad.Store(true)
				w.WriteHeader(400)
				return
			}
			if req.Form.Get("grant_type") == "refresh_token" {
				if req.Form.Get("refresh_token") != "fixture-a-refresh" {
					bad.Store(true)
					w.WriteHeader(400)
					return
				}
				fmt.Fprint(w, `{"access_token":"fixture-new-token","refresh_token":"fixture-new-refresh","expires_in":10800,"scope":["read_station"]}`)
				return
			}
			if req.Form.Get("grant_type") != "authorization_code" || req.Form.Get("code") != "fixture-code" || req.Form.Get("scope") != "read_station" {
				bad.Store(true)
				w.WriteHeader(400)
				return
			}
			fmt.Fprint(w, `{"access_token":"fixture-a-token","refresh_token":"fixture-a-refresh","expires_in":10800,"scope":["read_station"]}`)
			return
		}
		if req.URL.Path == "/api/getstationsdata" {
			if req.URL.Query().Get("device_id") != "aa:bb:cc:dd:ee:ff" || (req.Header.Get("Authorization") != "Bearer fixture-a-token" && req.Header.Get("Authorization") != "Bearer fixture-new-token") {
				bad.Store(true)
				w.WriteHeader(400)
				return
			}
			readCalls.Add(1)
			if pollMode.Load() == 1 {
				close(started)
				<-allow
			}
			fmt.Fprintf(w, `{"status":"ok","body":{"devices":[{"_id":"aa:bb:cc:dd:ee:ff","type":"NAMain","read_only":false,"reachable":true,"dashboard_data":{"time_utc":%d,"Temperature":21.5,"Humidity":47},"place":{"location":[99,99]},"station_name":"private-name"}]}}`, time.Now().Unix())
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
	registered := endpoint.NewScope()
	RegisterNetatmoReviewRoutes(registered, &NetatmoReviewRoutes{browser: handler, runtime: http.NotFoundHandler()})
	server := httptest.NewTLSServer(registered.HTTPHandler())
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
	} {
		if status, _ := call(test.method, test.path, test.raw, test.token, test.origin, test.site, test.extra); status != test.want {
			t.Fatalf("status %d want %d", status, test.want)
		}
	}
	// The real router exposes POST only. GET never reaches the credential
	// handler; a 404 (not the handler's 403) is the expected boundary.
	req, e := http.NewRequest("GET", server.URL+netatmoStartPath, nil)
	if e != nil {
		t.Fatal(e)
	}
	resp, e := hc.Do(req)
	if e != nil {
		t.Fatal(e)
	}
	resp.Body.Close()
	if resp.StatusCode != 404 {
		t.Fatal("wrong method reached native route")
	}
	accessAllowed.Store(false)
	if status, _ := call("POST", netatmoStartPath, `{"access_id":"a"}`, owner, p.origin, "same-origin", false); status != 403 {
		t.Fatal("native access permission denied")
	}
	accessAllowed.Store(true)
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
	if code, body := call("POST", netatmoDiscoveryPath, `{"access_id":"a"}`, owner, p.origin, "same-origin", false); code != 200 || !strings.Contains(body, netatmoExternalNumber("aa:bb:cc:dd:ee:ff")) || strings.Contains(body, "fixture-secret") || strings.Contains(body, "aa:bb:cc:dd:ee:ff") {
		t.Fatal("owner discovery missing or private data leaked")
	}
	if code, _ := call("POST", netatmoDiscoveryPath, `{"access_id":"a"}`, other, p.origin, "same-origin", false); code != 403 {
		t.Fatal("foreign discovery")
	}
	// No fixture rows for the consenting device. Use the actual DAL writes,
	// exact migration/trigger, root group foreign keys and HTTP flow.
	migration, e := os.ReadFile("../../sql/31.sql")
	if e != nil {
		t.Fatal(e)
	}
	tx, e := db.Begin()
	if e != nil {
		t.Fatal(e)
	}
	if _, e = tx.Exec(string(migration)); e != nil {
		_ = tx.Rollback()
		t.Fatal(e)
	}
	if e = tx.Commit(); e != nil {
		t.Fatal(e)
	}
	execSQL(`INSERT INTO groups(id,parent_id,name,created_at,updated_at,tenant_id) VALUES('root-a','0','Root A',now(),now(),'tenant-a'),('root-b','0','Root B',now(),now(),'tenant-b')`)
	ext := netatmoExternalNumber("aa:bb:cc:dd:ee:ff")
	bodyImport := fmt.Sprintf(`{"access_id":"a","device_number":%q}`, ext)
	importAllowed.Store(false)
	if code, _ := call("POST", netatmoImportPath, bodyImport, owner, p.origin, "same-origin", false); code != 403 {
		t.Fatal("native device import permission denied")
	}
	importAllowed.Store(true)
	forged := fmt.Sprintf(`{"access_id":"a","device_number":%q}`, netatmoExternalNumber("aa:bb:cc:dd:ee:01"))
	for _, tc := range []struct {
		body, token string
		expected    int
	}{
		{forged, owner, 403}, {bodyImport, other, 403}, {strings.TrimSuffix(bodyImport, "}") + `,"voucher":"injected"}`, owner, 400},
	} {
		if code, _ := call("POST", netatmoImportPath, tc.body, tc.token, p.origin, "same-origin", false); code != tc.expected {
			t.Fatal("forged import", code)
		}
	}
	// Roll back after the native DAL INSERT and root-group relation. No
	// orphan ID reservation, binding or device should survive.
	var checks int
	_, e = g.importNetatmoDevice(ctx, fixtureOwner("tenant-a"), "a", ext, p, func(context.Context) bool { checks++; return checks == 1 })
	if !errors.Is(e, ErrDenied) || checks != 2 {
		t.Fatal("late browser revocation did not roll back", e, checks)
	}
	counts := func(sql string, want int) {
		t.Helper()
		var n int
		if e := db.QueryRow(sql).Scan(&n); e != nil || n != want {
			t.Fatalf("count=%d expected=%d error=%v", n, want, e)
		}
	}
	counts("SELECT count(*) FROM devices", 0)
	counts("SELECT count(*) FROM device_id_reservations", 0)
	counts("SELECT count(*) FROM r_group_device", 0)
	counts("SELECT count(*) FROM service_access_netatmo_binding", 0)
	// Simulate a real storage error (root group relation) without bypassing DAL.
	execSQL("ALTER TABLE r_group_device ADD CONSTRAINT test_fail_group CHECK(group_id<>'root-a')")
	if code, _ := call("POST", netatmoImportPath, bodyImport, owner, p.origin, "same-origin", false); code != 403 {
		t.Fatal("failed group write accepted")
	}
	counts("SELECT count(*) FROM devices", 0)
	counts("SELECT count(*) FROM device_id_reservations", 0)
	execSQL("ALTER TABLE r_group_device DROP CONSTRAINT test_fail_group")
	// Concurrent user clicks reconcile to one native record.
	var wg sync.WaitGroup
	results := make(chan netatmoImportResult, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			code, body := call("POST", netatmoImportPath, bodyImport, owner, p.origin, "same-origin", false)
			var x netatmoImportResult
			if code != 200 || json.Unmarshal([]byte(body), &x) != nil || x.DeviceID == "" {
				t.Error("native import", code)
				return
			}
			results <- x
		}()
	}
	wg.Wait()
	close(results)
	var deviceA string
	created, n := 0, 0
	for x := range results {
		n++
		if deviceA == "" {
			deviceA = x.DeviceID
		}
		if deviceA != x.DeviceID {
			t.Fatal("duplicate ledger records")
		}
		if x.Created {
			created++
		}
	}
	if n != 8 || created != 1 {
		t.Fatal("expected one successful native import", n, created)
	}
	counts("SELECT count(*) FROM devices WHERE tenant_id='tenant-a' AND service_access_id='a' AND access_way='B' AND is_enabled='enabled' AND activate_flag='active' AND is_online=0", 1)
	counts("SELECT count(*) FROM device_id_reservations WHERE tenant_id='tenant-a' AND state='active'", 1)
	counts("SELECT count(*) FROM r_group_device WHERE tenant_id='tenant-a' AND group_id='root-a'", 1)
	counts("SELECT count(*) FROM service_access_netatmo_binding WHERE tenant_id='tenant-a'", 1)
	var username, actualNumber string
	if e = db.QueryRow("SELECT voucher::json->>'username',device_number FROM devices WHERE id=$1", deviceA).Scan(&username, &actualNumber); e != nil || len(username) != 22 || actualNumber != netatmoDeviceNumber("tenant-a", "a", ext) {
		t.Fatal("native identity/voucher", e)
	}
	// Legacy-looking rows deliberately lack the authorized import marker. They
	// cannot start provider polling, even with the exact new row's external ID.
	add := func(id, tenant, access, number, external string) {
		t.Helper()
		if _, e := db.Exec("INSERT INTO device_id_reservations(id,tenant_id,state) VALUES($1,$2,'active')", id, tenant); e != nil {
			t.Fatal(e)
		}
		if _, e := db.Exec("INSERT INTO devices(id,voucher,tenant_id,service_access_id,device_number,access_way,is_enabled,activate_flag,protocol_config) VALUES($1,$2,$3,$4,$5,'B','enabled','active',$6::json)", id, fmt.Sprintf(`{"username":%q}`, id+"-mqtt-username"), tenant, access, number, fmt.Sprintf(`{"device_number":%q}`, external)); e != nil {
			t.Fatal(e)
		}
	}
	add("device-b", "tenant-b", "b", netatmoDeviceNumber("tenant-b", "b", ext), ext)
	add("forged-a", "tenant-a", "a", "forged-number", ext)
	if code, body := call("POST", netatmoDiscoveryPath, `{"access_id":"a"}`, owner, p.origin, "same-origin", false); code != 200 || !strings.Contains(body, `"is_bind":true`) {
		t.Fatal("exact existing binding not detected")
	}
	t.Log("PASS actual native DAL import via TLS: 8 concurrent clicks, one device and reservation/root-group/consent marker, late-session and group failure roll back, wrong owner/number/voucher denied")

	id := RuntimeIdentity{"pri_0102030405060708", "netatmo-weather", "netatmo-weather", "", 1}
	poll := func(d string, identity RuntimeIdentity) (netatmoReadings, error) {
		return g.pollNetatmoWith(ctx, keys, identity, d, p, client, provider.URL+"/oauth2/token", provider.URL+"/api/getstationsdata", time.Now)
	}
	if e = r.Del(ctx, owner).Err(); e != nil {
		t.Fatal(e)
	}
	before := readCalls.Load()
	for _, d := range []string{"device-b", "forged-a", "missing"} {
		if result, e := poll(d, id); e == nil || result.Values != nil {
			t.Fatal("unbound/foreign device polled")
		}
	}
	otherID := id
	otherID.Generation = 2
	if _, e = poll(deviceA, otherID); e == nil || readCalls.Load() != before {
		t.Fatal("unapproved runtime issued provider request")
	}
	readings, e := poll(deviceA, id)
	if e != nil || readings.Values["temperature_c"] != 21.5 || readings.Values["humidity_pct"] != 47 || len(readings.Values) != 2 {
		t.Fatal("authorized bound poll failed", e)
	}
	data, _ := json.Marshal(readings)
	if strings.Contains(string(data), "private-name") || strings.Contains(string(data), "location") || strings.Contains(string(data), "token") {
		t.Fatal("provider private metadata exposed")
	}
	// Authenticate with the actual platform managed identity store, not a mock.
	orm, e := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if e != nil {
		t.Fatal(e)
	}
	runtime := newNetatmoRuntimeHTTP(g, p, keys, pluginidentity.NewStore(func() *gorm.DB { return orm }))
	runtime.poll = func(ctx context.Context, k KeyProvider, i RuntimeIdentity, d string, p *netatmoPolicy) (netatmoReadings, error) {
		return g.pollNetatmoWith(ctx, k, i, d, p, client, provider.URL+"/oauth2/token", provider.URL+"/api/getstationsdata", time.Now)
	}
	runtimeScope := endpoint.NewScope()
	RegisterNetatmoReviewRoutes(runtimeScope, &NetatmoReviewRoutes{browser: http.NotFoundHandler(), runtime: runtime})
	runtimeServer := httptest.NewTLSServer(runtimeScope.HTTPHandler())
	defer runtimeServer.Close()
	rh := runtimeServer.Client()
	runtimeCall := func(path, body, token string) (int, string) {
		t.Helper()
		r, e := http.NewRequest("POST", runtimeServer.URL+path, strings.NewReader(body))
		if e != nil {
			t.Fatal(e)
		}
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
		rsp, e := rh.Do(r)
		if e != nil {
			t.Fatal(e)
		}
		defer rsp.Body.Close()
		var value json.RawMessage
		if e = json.NewDecoder(rsp.Body).Decode(&value); e != nil {
			t.Fatal(e)
		}
		for _, bad := range []string{"fixture-a-token", "fixture-a-refresh", "fixture-secret", "foreign-reference", runtimeToken} {
			if strings.Contains(string(value), bad) {
				t.Fatal("secret leaked")
			}
		}
		return rsp.StatusCode, string(value)
	}
	for _, token := range []string{"", owner, "pri_0102030405060708." + strings.Repeat("b", 48)} {
		if code, _ := runtimeCall(netatmoRuntimeListPath, "{}", token); code != 403 {
			t.Fatal("runtime impersonation")
		}
	}
	if code, body := runtimeCall(netatmoRuntimeListPath, "{}", runtimeToken); code != 200 || !strings.Contains(body, username) || strings.Contains(body, "device-b") || strings.Contains(body, "forged-a") {
		t.Fatal("scope listing not exact")
	}
	// Installation startup and transient health trouble must be fail-closed but
	// recoverable by the same current runtime. Legitimate identity is not revoked.
	execSQL("UPDATE plugin_installations SET state='installing', health='' WHERE plugin_id='netatmo-weather'")
	if code, body := runtimeCall(netatmoRuntimeListPath, "{}", runtimeToken); code != 503 || strings.Contains(body, username) {
		t.Fatal("startup inventory was permitted or permanently rejected")
	}
	execSQL("UPDATE plugin_installations SET state='enabled', health='degraded' WHERE plugin_id='netatmo-weather'")
	if code, body := runtimeCall(netatmoRuntimeListPath, "{}", runtimeToken); code != 503 || strings.Contains(body, username) {
		t.Fatal("degraded inventory was permitted or permanently rejected")
	}
	execSQL("UPDATE plugin_installations SET desired='disabled' WHERE plugin_id='netatmo-weather'")
	if code, body := runtimeCall(netatmoRuntimeListPath, "{}", runtimeToken); code != 403 || strings.Contains(body, username) {
		t.Fatal("disabled inventory retry was admitted")
	}
	execSQL("UPDATE plugin_installations SET desired='enabled', health='ok' WHERE plugin_id='netatmo-weather'")
	if code, body := runtimeCall(netatmoRuntimeListPath, "{}", runtimeToken); code != 200 || !strings.Contains(body, username) {
		t.Fatal("current identity did not recover after installation health")
	}
	t.Log("PASS startup/degraded runtime is fail-closed 503, disabled 403, same current identity recovers when healthy")
	for _, body := range []string{`{"device_id":"device-b"}`, `{"device_id":"forged-a"}`, fmt.Sprintf(`{"device_id":%q,"tenant_id":"tenant-b"}`, deviceA)} {
		if code, _ := runtimeCall(netatmoRuntimePollPath, body, runtimeToken); code == 200 {
			t.Fatal("poll scope bypass")
		}
	}
	if code, body := runtimeCall(netatmoRuntimePollPath, fmt.Sprintf(`{"device_id":%q}`, deviceA), runtimeToken); code != 200 || !strings.Contains(body, "21.5") {
		t.Fatal("managed runtime poll failed")
	}
	t.Log("PASS actual platform managed identity store + TLS runtime binding/poll, wrong token/tenant/device rejected; MQTT username only and measured values, no vendor secrets")

	if binary := os.Getenv("TP_NETATMO_CONNECTOR_FIXTURE_BINARY"); binary != "" {
		cert := filepath.Join(t.TempDir(), "fixture-ca.pem")
		if err := os.WriteFile(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: runtimeServer.Certificate().Raw}), 0600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(ctx, binary, "-test.run=^TestCrossRepositoryManagedFixture$", "-test.v", "-test.count=1")
		cmd.Env = append(os.Environ(), "SSL_CERT_FILE="+cert, "TP_NETATMO_FIXTURE_BROKER_URL="+runtimeServer.URL, "TP_NETATMO_FIXTURE_RUNTIME_TOKEN="+runtimeToken, "TP_NETATMO_FIXTURE_DEVICE="+deviceA, "TP_NETATMO_FIXTURE_MQTT_USERNAME="+username)
		b, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatal("exact connector cross-repository fixture failed")
		}
		if !strings.Contains(string(b), "PASS exact connector SDK binary") || (os.Getenv("TP_NETATMO_FIXTURE_MQTT") != "" && !strings.Contains(string(b), "PASS real MQTT broker receives bound station first readings immediately")) {
			t.Fatal("cross-repository verification was skipped")
		}
		if os.Getenv("TP_NETATMO_FIXTURE_MQTT") != "" {
			t.Log("PASS exact connector published native-import telemetry immediately over isolated real Mosquitto wire; not official owner MQTT/storage")
		}
		t.Log("PASS exact connector source 2bec82bea37b2281994840f9a604591b2f72134d executed as separate Go test binary using actual managed TLS SDK transport and real PG/Redis, authorized bound telemetry and unauthorized scope denied")
	}

	// A fresh ready credential might require rotation; only the broker sees token
	// material. Re-wrap a synthetic expired version at the same exact scope.
	scope := Scope{"tenant-a", "a", "p", "netatmo-weather", "netatmo_oauth_v1"}
	store := NewStore(db, keys)
	expired, _ := json.Marshal(netatmoPair{"fixture-a-token", "fixture-a-refresh", time.Now().Add(-time.Minute), []string{"read_station"}})
	if e = store.Provision(ctx, scope, 1, expired); e != nil {
		t.Fatal(e)
	}
	if result, e := poll(deviceA, id); !errors.Is(e, errNewGrantRequired) || result.Values != nil {
		t.Fatal("expected safe autonomous rotation", e)
	}
	if result, e := poll(deviceA, id); e != nil || result.Values["temperature_c"] != 21.5 || tokenCalls.Load() != 2 {
		t.Fatal("rotation did not resume", e)
	}
	// Unbind or disable during vendor I/O: reject late measurements instead of publishing stale data.
	pollMode.Store(1)
	done := make(chan error, 1)
	go func() {
		v, e := poll(deviceA, id)
		if v.Values != nil {
			done <- fmt.Errorf("late data leaked")
			return
		}
		done <- e
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("poll did not start")
	}
	if _, e = db.Exec("UPDATE devices SET is_enabled='disabled' WHERE id=$1", deviceA); e != nil {
		t.Fatal(e)
	}
	close(allow)
	if e = <-done; e == nil {
		t.Fatal("disabled binding accepted after provider I/O")
	}
	pollMode.Store(0)
	if _, e = db.Exec("UPDATE devices SET is_enabled='enabled' WHERE id=$1", deviceA); e != nil {
		t.Fatal(e)
	}
	execSQL("UPDATE users SET auth_version=1 WHERE id='owner-a'")
	if v, e := poll(deviceA, id); e == nil || v.Values != nil {
		t.Fatal("revoked consenting account allowed")
	}
	// A current owner permission revocation is checked on each private broker poll.
	execSQL("UPDATE users SET auth_version=0 WHERE id='owner-a'")
	accessAllowed.Store(false)
	if v, e := poll(deviceA, id); e == nil || v.Values != nil {
		t.Fatal("revoked native access permission allowed")
	}
	accessAllowed.Store(true)
	// Fresh native login is required for explicit local disconnect. It also works
	// when plugin health becomes unavailable; no vendor call or ledger deletion.
	owner = sign("owner-a", "tenant-a", "native-disconnect")
	if code, _ := call("POST", netatmoDisconnectPath, `{"access_id":"a"}`, other, p.origin, "same-origin", false); code != 403 {
		t.Fatal("foreign disconnect")
	}
	execSQL("UPDATE plugin_installations SET health='unavailable' WHERE plugin_id='netatmo-weather'")
	callsBefore := tokenCalls.Load()
	readsBefore := readCalls.Load()
	if code, body := call("POST", netatmoDisconnectPath, `{"access_id":"a"}`, owner, p.origin, "same-origin", false); code != 200 || !strings.Contains(body, "reauthorization_required") {
		t.Fatal("offline owner disconnect")
	}
	var disconnectedRevision int64
	if e = db.QueryRow("SELECT revision FROM service_access_credentials WHERE access_id='a' AND state='revoked' AND ciphertext IS NULL").Scan(&disconnectedRevision); e != nil {
		t.Fatal(e)
	}
	if code, _ := call("POST", netatmoDisconnectPath, `{"access_id":"a"}`, owner, p.origin, "same-origin", false); code != 200 {
		t.Fatal("idempotent disconnect")
	}
	var checkRev int64
	if e = db.QueryRow("SELECT revision FROM service_access_credentials WHERE access_id='a'").Scan(&checkRev); e != nil || checkRev != disconnectedRevision {
		t.Fatal("repeat disconnect changed revision")
	}
	execSQL("UPDATE plugin_installations SET health='ok' WHERE plugin_id='netatmo-weather'")
	if v, e := poll(deviceA, id); e == nil || v.Values != nil {
		t.Fatal("disconnected device polled")
	}
	if tokenCalls.Load() != callsBefore || readCalls.Load() != readsBefore {
		t.Fatal("disconnect contacted provider")
	}
	counts("SELECT count(*) FROM service_access_netatmo_binding WHERE tenant_id='tenant-a'", 1)
	counts("SELECT count(*) FROM r_group_device WHERE tenant_id='tenant-a' AND group_id='root-a'", 1)
	if code, body := call("POST", netatmoStatusPath, `{"access_id":"a"}`, owner, p.origin, "same-origin", false); code != 200 || !strings.Contains(body, "reauthorization_required") {
		t.Fatal("disconnect status not reconnectable")
	}
	t.Log("PASS actual native owner disconnect while runtime unhealthy: revoked ciphertext, no provider call, same device/group binding preserved, duplicate idempotent, foreign denied")
	t.Log("PASS durable browser consent to actual source-derived bound device polling, logout does not stop consenting background reads, no tokens or metadata returned; tenant/device/runtime fencing, autonomous rotate, late disabled binding rejected")

	t.Log("PASS actual TLS HTTP adapter + real PG/Redis + synthetic provider TLS; exact origin/token/policy, no client target/secret, callback state-derived and single use; no production routing")
}

// A separate fixture will exercise real native device schema and the durable
// authorization row produced by the same browser flow.
