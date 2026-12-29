package servicecredential

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"github.com/golang-jwt/jwt"
	"github.com/redis/go-redis/v9"
	"io"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Separate explicit CI-only experiment with a real private PostgreSQL DB
// and independent HAP-python accessory on a dedicated RFC1918 loopback alias.
// No credentials in environment, argv or log; ephemeral private inherited pipes.
func TestHAPTrustedReadWirePG(t *testing.T) {
	dsn := os.Getenv("TP_HAP_WIRE_TEST_PG_DSN")
	python := os.Getenv("TP_HAP_WIRE_PYTHON")
	if dsn == "" || python == "" {
		t.Skip("isolated HAP wire and database required")
	}
	if os.Getenv("GITHUB_ACTIONS") != "true" || !strings.Contains(dsn, "host=127.0.0.1") || !strings.Contains(dsn, "dbname=hap_wire_fixture") || !filepath.IsAbs(python) {
		t.Fatal("dedicated CI fixture only")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	db, e := sql.Open("pgx", dsn)
	if e != nil {
		t.Fatal("fixture database open")
	}
	defer db.Close()
	var occupied bool
	if e = db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pg_tables WHERE schemaname='public')").Scan(&occupied); e != nil || occupied {
		t.Fatal("empty fixture only")
	}
	for _, f := range []string{"official_service_access_prefix.sql", "private_credentials.candidate.sql", "official_runtime_identity.sql", "private_grants.candidate.sql", "official_owner_scope.sql"} {
		b, e := os.ReadFile(filepath.Join("testdata", f))
		if e != nil {
			t.Fatal("fixture schema")
		}
		if _, e = db.ExecContext(ctx, string(b)); e != nil {
			t.Fatal("schema failed", e)
		}
	}
	for _, q := range []string{
		"INSERT INTO service_plugins(id,name,service_identifier,service_type,create_at,update_at) VALUES('hp','hap-fixture','homekit-controller',2,now(),now())",
		"INSERT INTO service_access(id,name,service_plugin_id,voucher,tenant_id,create_at,update_at) VALUES('ha','fixture','hp','non-secret-ref','tenant-a',now(),now())",
		"INSERT INTO plugin_runtime_identities(instance_id,plugin_instance,service_identifier,tenant_id,generation,secret_sha256,expires_at) VALUES('pri_hap','homekit-controller','homekit-controller','',1,repeat('b',64),now()+interval '10 minutes')",
	} {
		if _, e = db.ExecContext(ctx, q); e != nil {
			t.Fatal("fixture seed", e)
		}
	}
	seedOwnerFixture(t, db, "homekit-controller")
	script, e := filepath.Abs("testdata/hap_wire/fixture.py")
	if e != nil {
		t.Fatal("fixture script")
	}
	cmd := exec.CommandContext(ctx, python, "-I", "-B", script)
	// -I ignores PYTHONPATH; script explicitly prepends its own fixture directory.
	cmd.Env = []string{"TP_HAP_WIRE_FIXTURE=1", "PATH=/usr/bin:/bin", "LANG=C.UTF-8", "PYTHONUNBUFFERED=1"}
	stdin, e := cmd.StdinPipe()
	if e != nil {
		t.Fatal("pipe")
	}
	stdout, e := cmd.StdoutPipe()
	if e != nil {
		t.Fatal("pipe")
	}
	cmd.Stderr = io.Discard
	if e = cmd.Start(); e != nil {
		t.Fatal("start local trusted fixture")
	}
	defer func() { _ = stdin.Close(); _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	reader := bufio.NewScanner(stdout)
	reader.Buffer(make([]byte, 8192), 8192)
	next := func(out any) bool {
		if !reader.Scan() {
			return false
		}
		return json.Unmarshal(reader.Bytes(), out) == nil
	}
	worker, e := filepath.Abs("../../tools/homekit-review/transport.py")
	if e != nil {
		t.Fatal("trusted worker path")
	}
	invoke := func(op context.Context, req any, result any) error {
		body, e := json.Marshal(req)
		if e != nil || len(body) > 8192 {
			return ErrInvalid
		}
		defer clear(body)
		child := exec.CommandContext(op, python, "-I", "-B", worker)
		child.Env = []string{"PATH=/usr/bin:/bin", "LANG=C.UTF-8", "PYTHONUNBUFFERED=1"}
		child.Stdin = bytes.NewReader(body)
		child.Stderr = io.Discard
		output, e := child.Output()
		defer clear(output)
		if e != nil || len(output) > 8192 || json.Unmarshal(output, result) != nil {
			return ErrUnavailable
		}
		return nil
	}
	var registration struct {
		AccessoryID string `json:"accessory_id"`
		PIN         string `json:"pin"`
	}
	if !next(&registration) || registration.PIN == "" {
		t.Fatal("private fixture registration failed")
	}
	ip := netip.MustParseAddr("192.168.250.250")
	target := HAPTarget{ip, 51245, registration.AccessoryID, 2}
	sibling := target
	sibling.AID = 3
	var keys fixtureKeys
	if _, e = rand.Read(keys.key[:]); e != nil {
		t.Fatal("test randomness")
	}
	s := Scope{"tenant-a", "ha", "hp", "homekit-controller", "hap_ip_v1"}
	id := RuntimeIdentity{"pri_hap", "homekit-controller", "homekit-controller", "", 1}
	owner := fixtureOwner(s.TenantID)
	g := NewGrantStore(db)
	redisClient := redis.NewClient(&redis.Options{Addr: "127.0.0.1:6379", DB: 14})
	defer redisClient.Close()
	if n, e := redisClient.DBSize(ctx).Result(); e != nil || n != 0 {
		t.Fatal("fresh fixture Redis required")
	}
	key := make([]byte, 32)
	if _, e = rand.Read(key); e != nil {
		t.Fatal("session randomness")
	}
	token, e := jwt.NewWithClaims(jwt.SigningMethodHS256, browserClaims{ID: owner.UserID, TenantID: owner.TenantID, Authority: owner.Authority, AuthVersion: owner.AuthVersion, StandardClaims: jwt.StandardClaims{Id: "hap-wire-owner", ExpiresAt: time.Now().Add(time.Minute).Unix()}}).SignedString(key)
	if e != nil {
		t.Fatal("fixture sign")
	}
	if e = redisClient.Set(ctx, token, "1", time.Minute).Err(); e != nil {
		t.Fatal("fixture session")
	}
	policyPath := filepath.Join(t.TempDir(), "owner-policy.json")
	writeHAPFixturePolicy(t, policyPath, s, target)
	permit := true
	resolver := newHAPFileOwnerResolver(db, policyPath, func(p OwnerPrincipal, operation string) bool {
		return permit && p.TenantID == s.TenantID && operation == "api/v1/service/access"
	})
	browser := hapBrowserOwner{NewBrowserSessionVerifier(db, redisClient, key), g, resolver}
	permit = false
	if _, e = browser.status(ctx, token, s.AccessID); e == nil {
		t.Fatal("owner without operation permission")
	}
	permit = true
	if e = os.Chmod(policyPath, 0644); e != nil {
		t.Fatal("fixture mode")
	}
	if _, e = browser.status(ctx, token, s.AccessID); e == nil {
		t.Fatal("unprotected deployment policy accepted")
	}
	if e = os.Chmod(policyPath, 0600); e != nil {
		t.Fatal("restore fixture mode")
	}
	expectStatus := func(want string) {
		t.Helper()
		actual, e := browser.status(ctx, token, s.AccessID)
		if e != nil || actual != want {
			t.Fatal("owner status mismatch", e)
		}
	}
	expectStatus("not_paired")
	if _, e = browser.status(ctx, token, "foreign"); e == nil {
		t.Fatal("foreign access status")
	}
	enrollCalls := 0
	enroll := func(op context.Context, approved HAPTarget) ([]byte, error) {
		enrollCalls++
		if op.Err() != nil || approved != target {
			return nil, ErrDenied
		}
		req := map[string]any{"operation": "enroll", "pin": registration.PIN, "ip": approved.IP.String(), "port": approved.Port, "accessory_id": approved.AccessoryID, "aid": approved.AID}
		var result struct {
			Record   json.RawMessage `json:"record"`
			Verified bool            `json:"verified"`
		}
		if invoke(op, req, &result) != nil || !result.Verified || len(result.Record) == 0 {
			return nil, ErrUnavailable
		}
		return result.Record, nil
	}
	if e = g.enrollHAPForOwner(ctx, keys, fixtureOwner("tenant-b"), s, target, enroll); e == nil || enrollCalls != 0 {
		t.Fatal("foreign initial pairing")
	}
	if e = browser.enroll(ctx, keys, token, s.AccessID, enroll); e != nil || enrollCalls != 1 {
		t.Fatal("actual initial SRP enrollment", e)
	}
	registration.PIN = ""
	expectStatus("paired")
	writeHAPFixturePolicy(t, policyPath, s, sibling)
	expectStatus("owner_check_required")
	writeHAPFixturePolicy(t, policyPath, s, target)
	expectStatus("paired")
	t.Log("PASS actual native owner and PG scope from private deployment policy, denied missing operation and insecure file, changed child cannot report paired")
	if e = g.enrollHAPForOwner(ctx, keys, owner, s, target, enroll); e == nil || enrollCalls != 1 {
		t.Fatal("repeat initial SRP enrollment")
	}
	var active bool
	var state string
	if e = db.QueryRowContext(ctx, "SELECT t.active,e.state FROM service_access_hap_targets t JOIN service_access_hap_enroll_attempts e ON e.access_id=t.access_id WHERE t.access_id='ha'").Scan(&active, &state); e != nil || !active || state != "completed" {
		t.Fatal("atomic enrollment policy and receipt")
	}
	t.Log("PASS separate one-shot direct HAP transport against independent simulated accessory using real SRP and encrypted Pair Verify; Go owner enrollment protected in PG atomically; foreign and repeated attempt denied before wire")
	issue := func() string {
		t.Helper()
		v, e := g.IssueHAPForOwner(ctx, owner, s.AccessID, target, 30*time.Second)
		if e != nil {
			t.Fatal("target grant", e)
		}
		return v.raw
	}
	calls := 0
	wire := func(op context.Context, approved HAPTarget, key []byte) (hapLightReading, error) {
		calls++
		if approved != target || op.Err() != nil {
			return hapLightReading{}, ErrDenied
		}
		req := struct {
			Operation   string          `json:"operation"`
			Record      json.RawMessage `json:"record"`
			IP          string          `json:"ip"`
			Port        uint16          `json:"port"`
			AccessoryID string          `json:"accessory_id"`
			AID         uint16          `json:"aid"`
		}{"read", key, approved.IP.String(), approved.Port, approved.AccessoryID, approved.AID}
		var result struct {
			On         *bool  `json:"on"`
			Brightness *uint8 `json:"brightness"`
			Encrypted  bool   `json:"encrypted"`
		}
		if invoke(op, req, &result) != nil || result.On == nil || result.Brightness == nil || !result.Encrypted {
			return hapLightReading{}, ErrUnavailable
		}
		return hapLightReading{On: *result.On, Brightness: result.Brightness}, nil
	}
	grant := issue()
	denied := func(raw string, tgt HAPTarget) {
		t.Helper()
		r, e := g.readHAPForAuthorizedTarget(ctx, keys, raw, id, s, tgt, wire)
		if e == nil || r.On || r.Brightness != nil {
			t.Fatal("foreign or stale result")
		}
	}
	denied(grant, sibling)
	if calls != 0 {
		t.Fatal("foreign wire invocation")
	}
	got, e := g.readHAPForAuthorizedTarget(ctx, keys, grant, id, s, target, wire)
	if e != nil || !got.On || got.Brightness == nil || *got.Brightness != 42 || calls != 1 {
		t.Fatal("actual encrypted read failed", e)
	}
	denied(grant, target)
	if calls != 1 {
		t.Fatal("replay invoked wire")
	}
	revokeDuring := func(op context.Context, approved HAPTarget, key []byte) (hapLightReading, error) {
		// Actual encrypted independent read completes before returning to broker.
		r, e := wire(op, approved, key)
		if e != nil {
			return r, e
		}
		if !r.On || r.Brightness == nil || *r.Brightness != 42 {
			t.Fatal("incorrect synthetic value")
		}
		if e = g.RevokeHAPTargetForOwner(ctx, owner, s, 1); e != nil {
			t.Fatal("revoke during real wire read", e)
		}
		return r, nil
	}
	got, e = g.readHAPForAuthorizedTarget(ctx, keys, issue(), id, s, target, revokeDuring)
	if e == nil || got.On || got.Brightness != nil || calls != 2 {
		t.Fatal("late real wire response escaped")
	}
	if _, e = g.IssueHAPForOwner(ctx, owner, s.AccessID, target, time.Second); e == nil {
		t.Fatal("revoked target grant")
	}
	_ = json.NewEncoder(stdin).Encode(map[string]bool{"stop": true})
	expectStatus("owner_check_required")
	if e = redisClient.Del(ctx, token).Err(); e != nil {
		t.Fatal("logout")
	}
	if _, e = browser.status(ctx, token, s.AccessID); e == nil {
		t.Fatal("logged-out status accepted")
	}
	t.Log("PASS actual PG Redis native signed owner first pairing and bounded status, foreign and logout denied")
	t.Log("PASS actual PostgreSQL one-shot owner HAP grant to isolated independent encrypted HAP wire read; sibling and replay no wire, authorized data 42, revoked late actual read never returned")
}
