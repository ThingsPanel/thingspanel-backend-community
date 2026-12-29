package servicecredential

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"net/netip"
	"os"
	"strings"
	"testing"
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
	t.Log("PASS real PG initial HAP enrollment uncertain attempt durable no retry and no credential/target provision")
}
