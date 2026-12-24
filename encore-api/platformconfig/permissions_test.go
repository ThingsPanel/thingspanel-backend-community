package platformconfig

import (
	"context"
	"errors"
	"net"
	"os"
	"testing"

	"encore.app/platformconfig/app"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

func TestCurrentCommunityPolicy(t *testing.T) {
	dsn := os.Getenv("TP_PLATFORMCONFIG_TEST_DSN")
	if dsn == "" {
		t.Skip("TP_PLATFORMCONFIG_TEST_DSN is not configured")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil || !net.ParseIP(cfg.Host).IsLoopback() || cfg.Database != "tp_takeover_platformconfig" || cfg.User != "platformconfig_fixture" {
		t.Fatal("dedicated loopback fixture required")
	}
	for _, f := range cfg.Fallbacks {
		if !net.ParseIP(f.Host).IsLoopback() {
			t.Fatal("non-local fallback")
		}
	}
	db := stdlib.OpenDB(*cfg)
	defer db.Close()
	db.SetMaxOpenConns(1)
	exec := func(q string) {
		t.Helper()
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE TEMP TABLE users(id text,tenant_id text,authority text,status text);
 CREATE TEMP TABLE casbin_rule(ptype text,v0 text,v1 text,v2 text);
 INSERT INTO users VALUES('owner','a','TENANT_ADMIN','N'),('admin',NULL,'SYS_ADMIN','N');
 INSERT INTO casbin_rule VALUES ('g','owner','role',NULL),('g','role','shared',NULL),('g','admin','shared',NULL),
 ('g2','api/v1/dict/enum','read',NULL),('g2','read','dictionary',NULL),('g2','api/v1/dict/column','dictionary',NULL),
 ('p','shared','dictionary','allow')`)
	p := currentPolicy{db}
	check := func(user, tenant string, op app.Operation, want error) {
		t.Helper()
		err := p.Authorize(context.Background(), app.Principal{SubjectID: user, TenantID: tenant, Roles: []string{"platform_admin"}}, op)
		if !errors.Is(err, want) {
			t.Fatalf("user %s op %s: %v, want %v", user, op, err, want)
		}
	}
	check("owner", "a", app.ReadEnum, nil)
	check("owner", "b", app.ReadEnum, app.ErrUnauthorized)
	check("owner", "a", app.CreateColumn, app.ErrUnauthorized)
	check("admin", "", app.CreateColumn, nil)
	check("admin", "", app.ReadLanguages, app.ErrUnauthorized)
	check("admin", "", app.Operation("unregistered"), app.ErrUnauthorized)
	exec("UPDATE pg_temp.users SET status='D' WHERE id='admin'")
	check("admin", "", app.CreateColumn, app.ErrUnauthorized)
	exec("DELETE FROM pg_temp.casbin_rule WHERE ptype='p'")
	check("owner", "a", app.ReadEnum, app.ErrUnauthorized)
	exec("ALTER TABLE pg_temp.casbin_rule DROP COLUMN v2")
	check("owner", "a", app.ReadEnum, app.ErrUnavailable)
}

func TestMenuScope(t *testing.T) {
	for _, tc := range []struct{ tenant, role, enabled, want string }{
		{"a", "TENANT_ADMIN", "a,b", "tenant"}, {"a", "TENANT_ADMIN", "", ""}, {"a", "TENANT_ADMIN", "b", ""},
		{"", "SYS_ADMIN", "*", "platform"}, {"a", "TENANT_USER", "*", ""},
	} {
		if got := menuNotificationScope(tc.tenant, []string{tc.role}, tc.enabled); got != tc.want {
			t.Errorf("%+v got %q", tc, got)
		}
	}
}
