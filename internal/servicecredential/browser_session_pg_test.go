package servicecredential

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt"
	"github.com/redis/go-redis/v9"
)

func TestBrowserSessionPG(t *testing.T) {
	dsn := os.Getenv("TP_BROWSER_SESSION_TEST_PG_DSN")
	addr := os.Getenv("TP_BROWSER_SESSION_TEST_REDIS")
	if dsn == "" || addr == "" {
		t.Skip("dedicated local PG and Redis required")
	}
	if !strings.Contains(dsn, "host=127.0.0.1") || !strings.Contains(dsn, "dbname=browser_session_fixture") || addr != "127.0.0.1:6379" {
		t.Fatal("disposable fixture only")
	}
	db, e := sql.Open("pgx", dsn)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	var occupied bool
	if e = db.QueryRow("SELECT EXISTS(SELECT 1 FROM pg_tables WHERE schemaname='public')").Scan(&occupied); e != nil || occupied {
		t.Fatal("fresh DB required")
	}
	b, e := os.ReadFile("testdata/official_owner_scope.sql")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = db.Exec(string(b)); e != nil {
		t.Fatal(e)
	}
	if _, e = db.Exec("INSERT INTO users(id,phone_number,email,status,authority,password,tenant_id,auth_version) VALUES('owner-a','fixture','fixture@example.invalid','N','TENANT_ADMIN','not-a-password','tenant-a',5)"); e != nil {
		t.Fatal(e)
	}
	ctx := context.Background()
	r := redis.NewClient(&redis.Options{Addr: addr, DB: 7})
	defer r.Close()
	if n, e := r.DBSize(ctx).Result(); e != nil || n != 0 {
		t.Fatal("fresh Redis DB required")
	}
	key := []byte(strings.Repeat("a", 32))
	v := NewBrowserSessionVerifier(db, r, key)
	if v == nil {
		t.Fatal("verifier missing")
	}
	if b, e := json.Marshal(v); e == nil || b != nil || strings.Contains(fmt.Sprintf("%#v", v), string(key)) {
		t.Fatal("verifier key leaked")
	}
	claim := browserClaims{ID: "owner-a", TenantID: "tenant-a", Authority: "TENANT_ADMIN", AuthVersion: 5, StandardClaims: jwt.StandardClaims{Id: "unique-synthetic-jti", ExpiresAt: time.Now().Add(time.Minute).Unix()}}
	sign := func(c browserClaims, k []byte, method jwt.SigningMethod) string {
		t.Helper()
		token, e := jwt.NewWithClaims(method, c).SignedString(k)
		if e != nil {
			t.Fatal(e)
		}
		return token
	}
	live := sign(claim, key, jwt.SigningMethodHS256)
	if _, _, e = v.live(ctx, live); e == nil {
		t.Fatal("JWT without live Redis marker permitted")
	}
	if e = r.Set(ctx, live, "1", time.Minute).Err(); e != nil {
		t.Fatal(e)
	}
	owner, s, e := v.live(ctx, live)
	if e != nil || owner.UserID != "owner-a" || owner.TenantID != "tenant-a" || owner.AuthVersion != 5 || s != digestString(live) || s == live {
		t.Fatal("valid native session not established")
	}
	if before := r.TTL(ctx, live).Val(); before <= 0 || before > time.Minute {
		t.Fatal("session TTL changed")
	}
	bad := []browserClaims{claim, claim, claim, claim, claim, claim}
	bad[0].Authority = "SYS_ADMIN"
	bad[1].TenantID = "foreign"
	bad[2].Delegated = true
	bad[3].AuthVersion = 4
	bad[4].ExpiresAt = time.Now().Add(-time.Minute).Unix()
	bad[5].Id = ""
	for _, c := range bad {
		raw := sign(c, key, jwt.SigningMethodHS256)
		_ = r.Set(ctx, raw, "1", time.Minute).Err()
		if _, _, e = v.live(ctx, raw); e == nil {
			t.Fatal("bad session accepted")
		}
	}
	for _, raw := range []string{sign(claim, []byte(strings.Repeat("b", 32)), jwt.SigningMethodHS256), sign(claim, key, jwt.SigningMethodHS512), "ordinary-api-key"} {
		_ = r.Set(ctx, raw, "1", time.Minute).Err()
		if _, _, e = v.live(ctx, raw); e == nil {
			t.Fatal("bad algorithm, key or API key accepted")
		}
	}
	if e = r.Del(ctx, live).Err(); e != nil {
		t.Fatal(e)
	}
	if _, _, e = v.live(ctx, live); e == nil {
		t.Fatal("logged-out session still valid")
	}
	if e = r.Set(ctx, live, "1", time.Minute).Err(); e != nil {
		t.Fatal(e)
	}
	if _, e = db.Exec("UPDATE users SET auth_version=6 WHERE id='owner-a'"); e != nil {
		t.Fatal(e)
	}
	if _, _, e = v.live(ctx, live); e == nil {
		t.Fatal("stale auth version accepted")
	}
	t.Log("PASS real PG and Redis native signed owner, exact session digest, wrong signer/alg/role/delegated/version/tenant and logout denied; no API key fallback or TTL extension")
}
