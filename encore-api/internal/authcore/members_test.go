package authcore

import (
	"errors"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"gorm.io/gorm"
)

func TestMemberEditSessionVersion(t *testing.T) {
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
	_, err = db.Exec(`CREATE TEMP TABLE users(id text PRIMARY KEY,name text,tenant_id text,authority text,email text,status text,auth_version bigint,updated_at timestamptz);
 INSERT INTO users VALUES('member','Alice','short','TENANT_USER','a@example.test','N',7,now())`)
	if err != nil {
		t.Fatal(err)
	}
	store, err := (&SQLAccounts{DB: db}).managementDB()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		tenant, status string
		version        int
		want           error
	}{
		{"short", "N", 7, nil}, {"other", "F", 7, ErrForbidden}, {"short", "F", 8, nil}, {"short", "N", 9, nil},
	} {
		input := memberInput{ID: "member", Status: &tc.status, profileUpdate: profileUpdate{Name: "Renamed"}}
		actor := User{ID: "admin", TenantID: tc.tenant, Authority: "TENANT_ADMIN"}
		err = store.Transaction(func(tx *gorm.DB) error { return input.write(tx, actor, false, false, false, false) })
		if !errors.Is(err, tc.want) {
			t.Fatalf("status %s: %v", tc.status, err)
		}
		var version int
		var name string
		if err = db.QueryRow("SELECT name,auth_version FROM users WHERE id='member'").Scan(&name, &version); err != nil {
			t.Fatal(err)
		}
		if name != "Renamed" || version != tc.version {
			t.Fatalf("status %s: name %q, version %d, want %d", tc.status, name, version, tc.version)
		}
	}
}
