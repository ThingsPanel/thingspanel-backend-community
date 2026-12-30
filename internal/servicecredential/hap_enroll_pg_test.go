package servicecredential

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/golang-jwt/jwt"
	"github.com/redis/go-redis/v9"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"
)

func TestHAPEnrollmentFencePG(t *testing.T) {
	dsn := os.Getenv("TP_HAP_ENROLL_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("fresh PG required")
	}
	if !strings.Contains(dsn, "host=127.0.0.1") || !strings.Contains(dsn, "dbname=hap_enroll_fixture") {
		t.Fatal("isolated PG only")
	}
	db, e := sql.Open("pgx", dsn)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	ctx := context.Background()
	var occupied bool
	if e = db.QueryRow("SELECT EXISTS(SELECT 1 FROM pg_tables WHERE schemaname='public')").Scan(&occupied); e != nil || occupied {
		t.Fatal("empty DB required")
	}
	for _, f := range []string{"official_service_access_prefix.sql", "private_credentials.candidate.sql", "official_runtime_identity.sql", "private_grants.candidate.sql", "official_owner_scope.sql"} {
		raw, e := os.ReadFile("testdata/" + f)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = db.Exec(string(raw)); e != nil {
			t.Fatal(e)
		}
	}
	for _, q := range []string{
		"INSERT INTO service_plugins(id,name,service_identifier,service_type,create_at,update_at) VALUES('hp','hap-fixture','homekit-controller',2,now(),now())",
		"INSERT INTO service_access(id,name,service_plugin_id,voucher,tenant_id,create_at,update_at) VALUES('ha','fixture','hp','ref','tenant-a',now(),now())",
	} {
		if _, e = db.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	seedOwnerFixture(t, db, "homekit-controller")
	var keys fixtureKeys
	if _, e = rand.Read(keys.key[:]); e != nil {
		t.Fatal(e)
	}
	s := Scope{"tenant-a", "ha", "hp", "homekit-controller", "hap_ip_v1"}
	owner := fixtureOwner(s.TenantID)
	g := NewGrantStore(db)
	target := HAPTarget{netip.MustParseAddr("192.168.12.3"), 51239, "AA:BB:CC:DD:EE:FF", 2}
	calls := 0
	ambiguous := func(context.Context, HAPTarget) ([]byte, error) {
		calls++
		return nil, errors.New("private transport error")
	}
	if e = g.enrollHAPForOwner(ctx, keys, owner, s, target, ambiguous); e != ErrUnavailable || calls != 1 {
		t.Fatal("expected sanitized uncertain attempt")
	}
	if e = g.enrollHAPForOwner(ctx, keys, owner, s, target, ambiguous); e == nil || calls != 1 {
		t.Fatal("uncertain retry reached transport")
	}
	var state string
	if e = db.QueryRow("SELECT state FROM service_access_hap_enroll_attempts WHERE access_id='ha'").Scan(&state); e != nil || state != "claimed" {
		t.Fatal("durable terminal fence")
	}
	for _, table := range []string{"service_access_credentials", "service_access_hap_targets"} {
		var n int
		if e = db.QueryRow("SELECT count(*) FROM " + table).Scan(&n); e != nil || n != 0 {
			t.Fatal("uncertain attempt persisted successful binding")
		}
	}
	if _, e = db.Exec("INSERT INTO service_access(id,name,service_plugin_id,voucher,tenant_id,create_at,update_at) VALUES('hb','logout-case','hp','ref','tenant-a',now(),now())"); e != nil {
		t.Fatal("fixture seed")
	}
	second := s
	second.AccessID = "hb"
	redisClient := redis.NewClient(&redis.Options{Addr: "127.0.0.1:6379", DB: 13})
	defer redisClient.Close()
	if n, e := redisClient.DBSize(ctx).Result(); e != nil || n != 0 {
		t.Fatal("fresh Redis fixture")
	}
	signKey := make([]byte, 32)
	if _, e = rand.Read(signKey); e != nil {
		t.Fatal("random sign key")
	}
	token, e := jwt.NewWithClaims(jwt.SigningMethodHS256, browserClaims{ID: owner.UserID, TenantID: owner.TenantID, Authority: owner.Authority, AuthVersion: owner.AuthVersion, StandardClaims: jwt.StandardClaims{Id: "hap-enroll-logout", ExpiresAt: time.Now().Add(time.Minute).Unix()}}).SignedString(signKey)
	if e != nil {
		t.Fatal("sign")
	}
	if e = redisClient.Set(ctx, token, "1", time.Minute).Err(); e != nil {
		t.Fatal("session")
	}
	browser := hapBrowserOwner{NewBrowserSessionVerifier(db, redisClient, signKey), g, func(_ context.Context, p OwnerPrincipal, access string) (Scope, HAPTarget, error) {
		if p.TenantID != second.TenantID || access != second.AccessID {
			return Scope{}, HAPTarget{}, ErrDenied
		}
		return second, target, nil
	}}
	if st, e := browser.status(ctx, token, second.AccessID); e != nil || st != "not_paired" {
		t.Fatal("initial status")
	}
	pub, priv, e := ed25519.GenerateKey(rand.Reader)
	if e != nil {
		t.Fatal("fixture key")
	}
	ap, _, e := ed25519.GenerateKey(rand.Reader)
	if e != nil {
		t.Fatal("fixture accessory")
	}
	rec, _ := json.Marshal(map[string]any{"AccessoryIP": target.IP.String(), "AccessoryPort": target.Port, "AccessoryPairingID": target.AccessoryID, "AccessoryLTPK": hex.EncodeToString(ap), "iOSPairingId": "e82fc6d5-50e0-4a84-b3e7-8a1470092f41", "iOSDeviceLTSK": hex.EncodeToString(priv.Seed()), "iOSDeviceLTPK": hex.EncodeToString(pub), "Connection": "IP"})
	defer clear(rec)
	invoked := 0
	late := func(context.Context, HAPTarget) ([]byte, error) {
		invoked++
		if st, e := browser.status(ctx, token, second.AccessID); e != nil || st != "pairing_pending" {
			t.Fatal("pending status")
		}
		if e = redisClient.Del(ctx, token).Err(); e != nil {
			t.Fatal("logout during external operation")
		}
		return append([]byte(nil), rec...), nil
	}
	if e = browser.enroll(ctx, keys, token, second.AccessID, late); e == nil || invoked != 1 {
		t.Fatal("logout allowed result")
	}
	if e = browser.enroll(ctx, keys, token, second.AccessID, late); e == nil || invoked != 1 {
		t.Fatal("logged-out retried")
	}
	var total int
	if e = db.QueryRow("SELECT count(*) FROM service_access_credentials").Scan(&total); e != nil || total != 0 {
		t.Fatal("logout wrote credential")
	}
	if _, e = db.Exec("UPDATE service_access_hap_enroll_attempts SET expires_at=clock_timestamp()-interval '1 second' WHERE access_id='hb'"); e != nil {
		t.Fatal("fixture expiry")
	}
	if e = redisClient.Set(ctx, token, "1", time.Minute).Err(); e != nil {
		t.Fatal("fixture reauth")
	}
	if st, e := browser.status(ctx, token, second.AccessID); e != nil || st != "owner_check_required" {
		t.Fatal("ambiguous status")
	}
	if e = browser.enroll(ctx, keys, token, second.AccessID, late); e == nil || invoked != 1 {
		t.Fatal("ambiguous retry escaped")
	}
	t.Log("PASS real PG Redis exact native session logout during HAP enrollment denied before persistence, pending and owner-check status, no automatic retry")
	t.Log("PASS real PG initial HAP enrollment uncertain attempt durable no retry and no credential/target provision")
}
