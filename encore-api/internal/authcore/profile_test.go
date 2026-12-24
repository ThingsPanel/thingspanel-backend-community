package authcore

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

func TestProfileSessionAndInput(t *testing.T) {
	s, a, _ := fixture(t)
	ctx := context.Background()
	session, err := s.Issue(ctx, a.user)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/api/v1/board/user/update", nil)
	req.Header.Set("X-Token", session.Token)
	if _, err = s.CheckSelf(req); err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Api-Key", "key")
	if _, err = s.CheckSelf(req); !errors.Is(err, ErrUnauthorized) {
		t.Fatal(err)
	}
	req.Header.Del("X-Api-Key")
	req.Header.Add("X-Token", session.Token)
	if _, err = s.CheckSelf(req); !errors.Is(err, ErrUnauthorized) {
		t.Fatal(err)
	}
	s.Accounts = &actorAccounts{memoryAccounts: a, actor: User{ID: "admin", Status: "N", Authority: "SYS_ADMIN", Version: 2}}
	u := a.user
	u.Delegated, u.ActorID, u.ActorVersion = true, "admin", 2
	delegated, err := s.Issue(ctx, u)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Token", delegated.Token)
	if _, err = s.CheckSelf(req); !errors.Is(err, ErrForbidden) {
		t.Fatal(err)
	}
	session, err = s.Issue(ctx, a.user)
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{`{"id":"other","name":"x"}`, `{"tenant_id":"other"}`, `{"authority":"SYS_ADMIN"}`, `{"password":"new"}`, `{"email":"other"}`, `{"address":{"user_id":"other"}}`, `{"additional_info":"bad"}`, `{"name":"ok"}{}`, `{"phone_number":"x@example.com"}`} {
		req := httptest.NewRequest("POST", "/api/v1/board/user/update", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+session.Token)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		(&HTTP{Runtime: &Runtime{Core: s}}).ServeHTTP(w, req)
		if w.Code != 400 {
			t.Errorf("%s got %d", body, w.Code)
		}
	}
}

func TestProfilePostgres(t *testing.T) {
	dsn := os.Getenv("TP_AUTH_TEST_DSN")
	if dsn == "" {
		t.Skip("requires isolated notification_test PostgreSQL")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil || cfg.Database != "notification_test" {
		t.Fatal("invalid test database")
	}
	db := stdlib.OpenDB(*cfg)
	defer db.Close()
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`CREATE TEMP TABLE users(id varchar(36),name text,tenant_id text,status text,authority text,auth_version bigint,email text,phone_number text,organization text,timezone text,default_language text,avatar_url text,additional_info json,updated_at timestamptz);
 CREATE TEMP TABLE user_address(user_id text unique,country text,province text,city text CHECK(city<>'fail'),district text,street text,detailed_address text,postal_code text,address_label text,longitude text,latitude text,additional_info text,updated_time timestamptz);
 CREATE TEMP TABLE casbin_rule(ptype varchar(100),v0 varchar(100),v1 varchar(100),v2 varchar(100));
 INSERT INTO users VALUES ('u','before','short','N','TENANT_USER',1,'u@example.com',''),('v','other','other','N','TENANT_ADMIN',1,'v@example.com','+86 12345678')`)
	if err != nil {
		t.Fatal(err)
	}
	a := &SQLAccounts{DB: db}
	ctx := context.Background()
	u := User{ID: "u", TenantID: "short", Authority: "TENANT_USER", Version: 1}
	update := func(body string, want error) {
		t.Helper()
		var p profileUpdate
		if json.Unmarshal([]byte(body), &p) != nil || !p.normalize() {
			t.Fatal(body)
		}
		if err := a.updateProfile(ctx, u, p); !errors.Is(err, want) {
			t.Fatalf("%s: %v want %v", body, err, want)
		}
	}
	update(`{"name":"after","address":{"province":"P"},"phone_number":"12345679","phone_prefix":"+86","additional_info":"{}"}`, nil)
	update(`{"address":{"city":"C"},"additional_info":{"user_icon":"test"}}`, nil)
	update(`{"phone_number":"12345678"}`, ErrConflict)
	update(`{"name":"rollback","address":{"city":"fail"}}`, ErrUnavailable)
	u.TenantID = "other"
	update(`{"name":"wrong"}`, ErrUnauthorized)
	u.TenantID = "short"
	u.Version++
	update(`{"name":"stale"}`, ErrUnauthorized)
	u.Version--
	if _, err = db.Exec(`INSERT INTO casbin_rule VALUES('g2','api/v1/board/user/update','profile','')`); err != nil {
		t.Fatal(err)
	}
	update(`{"name":"denied"}`, ErrForbidden)
	if _, err = db.Exec(`INSERT INTO casbin_rule VALUES('g','u','role',''),('p','role','profile','allow')`); err != nil {
		t.Fatal(err)
	}
	update(`{"organization":"org"}`, nil)
	var n int
	if err = db.QueryRow(`SELECT count(*) FROM users JOIN user_address ON users.id=user_address.user_id WHERE name='after' AND city='C' AND province='P' AND organization='org' AND phone_number='+86 12345679' AND users.additional_info->>'user_icon'='test'`).Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}
