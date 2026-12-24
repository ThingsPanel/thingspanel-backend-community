package authcore

import (
	"context"
	"github.com/alicebob/miniredis/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/redis/go-redis/v9"
	"os"
	"testing"
	"time"
)

func TestNativePush(t *testing.T) {
	dsn := os.Getenv("TP_PLATFORMCONFIG_TEST_DSN")
	if dsn == "" {
		t.Skip("requires isolated local PostgreSQL")
	}
	cfg, e := pgx.ParseConfig(dsn)
	if e != nil || cfg.Host != "127.0.0.1" || cfg.Database != "tp_takeover_platformconfig" || cfg.User != "platformconfig_fixture" {
		t.Fatal("requires isolated local fixture")
	}
	db := stdlib.OpenDB(*cfg)
	defer db.Close()
	db.SetMaxOpenConns(1)
	_, e = db.Exec("CREATE TEMP TABLE app_push_devices(id uuid primary key,user_id text,tenant_id text,app_id text,cid text,session_hash text,expires_at timestamptz,auth_version bigint,active bool,installation_id text,platform text,updated_at timestamptz)")
	if e != nil {
		t.Fatal(e)
	}
	m := miniredis.RunT(t)
	c := redis.NewClient(&redis.Options{Addr: m.Addr()})
	defer c.Close()
	s := Service{Accounts: &SQLAccounts{DB: db}, Redis: c}
	u := User{ID: "user", TenantID: "tenant", SessionExpiry: time.Now().Add(time.Hour)}
	p := pushInput{CID: "cid", InstallationID: "inst", Platform: "ios", AppID: "app"}
	ctx := context.Background()
	bind := func(key string) string {
		id, e := s.savePush(ctx, key, u, p, false)
		if e != nil {
			t.Fatal(e)
		}
		return id
	}
	for _, k := range []string{"one", "two"} {
		m.Set(k, "1")
		m.SetTTL(k, time.Minute)
	}
	id := bind("one")
	if id == "" || id != bind("one") {
		t.Fatal("retry did not return original binding")
	}
	next := bind("two")
	if next == id {
		t.Fatal("session changed without a new binding")
	}
	if _, e = s.savePush(ctx, "one", u, p, true); e != nil {
		t.Fatal(e)
	}
	var active int
	if e = db.QueryRow("SELECT count(*) FROM app_push_devices WHERE active AND id=$1", next).Scan(&active); e != nil || active != 1 {
		t.Fatal(active, e)
	}
	m.Del("two")
	if _, e = s.savePush(ctx, "two", u, p, false); e != ErrUnauthorized {
		t.Fatal("expired session rebound", e)
	}
}
