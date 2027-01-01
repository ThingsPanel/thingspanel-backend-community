package servicecredential

import (
	"context"
	"crypto/rand"
	"database/sql"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestGrantPG(t *testing.T) {
	dsn := os.Getenv("TP_GRANT_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("fresh local PG grant DB required")
	}
	if !strings.Contains(dsn, "host=127.0.0.1") || !strings.Contains(dsn, "dbname=grant_fixture") {
		t.Fatal("fresh local grant_fixture only")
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
	for _, f := range []string{"official_service_access_prefix.sql", "private_credentials.candidate.sql", "official_runtime_identity.sql", "private_grants.candidate.sql"} {
		b, e := os.ReadFile("testdata/" + f)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = db.Exec(string(b)); e != nil {
			t.Fatal(e)
		}
	}
	exec := func(q string, a ...any) {
		t.Helper()
		if _, e := db.Exec(q, a...); e != nil {
			t.Fatal(e)
		}
	}
	exec("INSERT INTO service_plugins(id,name,service_identifier,service_type,create_at,update_at) VALUES('p','fixture','homekit-controller',2,now(),now())")
	exec("INSERT INTO service_access(id,name,service_plugin_id,voucher,tenant_id,create_at,update_at) VALUES('a','fixture','p','ref','tenant-a',now(),now()),('b','fixture2','p','ref','tenant-b',now(),now())")
	exec("INSERT INTO plugin_runtime_identities(instance_id,plugin_instance,service_identifier,tenant_id,generation,secret_sha256,expires_at) VALUES('pri_fixture','instance','homekit-controller','',1,repeat('a',64),now()+interval '10 minutes'),('pri_b','instance-b','homekit-controller','tenant-b',1,repeat('b',64),now()+interval '10 minutes')")
	var keys fixtureKeys
	if _, e = rand.Read(keys.key[:]); e != nil {
		t.Fatal(e)
	}
	s := Scope{"tenant-a", "a", "p", "homekit-controller", "hap_ip_v1"}
	other := Scope{"tenant-b", "b", "p", "homekit-controller", "hap_ip_v1"}
	id := RuntimeIdentity{"pri_fixture", "instance", "homekit-controller", "", 1}
	different := RuntimeIdentity{"pri_b", "instance-b", "homekit-controller", "tenant-b", 1}
	store := NewStore(db, keys)
	for _, p := range []Scope{s, other} {
		if e = store.Provision(ctx, p, 0, []byte(`{"fixture":"only-test"}`)); e != nil {
			t.Fatal(e)
		}
	}
	g := NewGrantStore(db)
	issue := func(ttl time.Duration) string {
		t.Helper()
		raw, e := g.IssueForOwner(ctx, s.TenantID, "TENANT_ADMIN", false, id, s, "read", ttl)
		if e != nil {
			t.Fatal(e)
		}
		return raw
	}
	for _, p := range []struct {
		tenant, role string
		delegated    bool
		id           RuntimeIdentity
	}{{"tenant-b", "TENANT_ADMIN", false, id}, {"tenant-a", "SYS_ADMIN", false, id}, {"tenant-a", "TENANT_ADMIN", true, id}, {"tenant-a", "TENANT_ADMIN", false, different}} {
		if _, e = g.IssueForOwner(ctx, p.tenant, p.role, p.delegated, p.id, s, "read", time.Second); e == nil {
			t.Fatal("issuer bypass")
		}
	}
	raw := issue(20 * time.Second)
	if _, e = g.UseHAP(ctx, keys, raw, id, other, "read"); e == nil {
		t.Fatal("cross tenant")
	}
	if _, e = g.UseHAP(ctx, keys, raw, different, s, "read"); e == nil {
		t.Fatal("wrong identity")
	}
	if _, e = g.UseHAP(ctx, keys, raw, id, s, "discover"); e == nil {
		t.Fatal("wrong operation")
	}
	if _, e = g.UseHAP(ctx, keys, strings.Repeat("0", 64), id, s, "read"); e == nil {
		t.Fatal("unknown grant")
	}
	var hash string
	if e = db.QueryRow("SELECT grant_sha256 FROM service_access_credential_grants").Scan(&hash); e != nil || hash == raw {
		t.Fatal("raw persisted")
	}
	start := make(chan struct{})
	var wins atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			b, e := g.UseHAP(ctx, keys, raw, id, s, "read")
			if e == nil {
				if string(b) != `{"fixture":"only-test"}` {
					t.Error("payload")
				}
				wins.Add(1)
			} else if e != ErrDenied {
				t.Errorf("unexpected error: %v", e)
			}
		}()
	}
	close(start)
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("wins %d", wins.Load())
	}
	if _, e = g.UseHAP(ctx, keys, raw, id, s, "read"); e == nil {
		t.Fatal("replay")
	}
	expired := issue(time.Millisecond)
	time.Sleep(30 * time.Millisecond)
	if _, e = g.UseHAP(ctx, keys, expired, id, s, "read"); e == nil {
		t.Fatal("expired")
	}
	stale := issue(time.Second * 20)
	if e = store.Provision(ctx, s, 1, []byte(`{"fixture":"new"}`)); e != nil {
		t.Fatal(e)
	}
	if _, e = g.UseHAP(ctx, keys, stale, id, s, "read"); e == nil {
		t.Fatal("stale revision")
	}
	stale = issue(time.Second * 20)
	if e = store.Revoke(ctx, s, 2); e != nil {
		t.Fatal(e)
	}
	if _, e = g.UseHAP(ctx, keys, stale, id, s, "read"); e == nil {
		t.Fatal("revoked credential")
	}
	if e = store.Provision(ctx, s, 3, []byte(`{"fixture":"new2"}`)); e != nil {
		t.Fatal(e)
	}
	stale = issue(time.Second * 20)
	exec("UPDATE plugin_runtime_identities SET revoked_at=now() WHERE instance_id='pri_fixture'")
	if _, e = g.UseHAP(ctx, keys, stale, id, s, "read"); e == nil {
		t.Fatal("revoked runtime")
	}
	// Setup isolated fixture deliberately simulates corrupted legacy row without revoke.
	exec("UPDATE plugin_runtime_identities SET revoked_at=NULL WHERE instance_id='pri_fixture'")
	stale = issue(time.Second * 20)
	exec("INSERT INTO plugin_runtime_identities(instance_id,plugin_instance,service_identifier,tenant_id,generation,secret_sha256,expires_at) VALUES('pri_new','instance','homekit-controller','',2,repeat('d',64),now()+interval '5 minutes')")
	if _, e = g.UseHAP(ctx, keys, stale, id, s, "read"); e == nil {
		t.Fatal("superseded runtime")
	}
	id.InstanceID = "pri_new"
	id.Generation = 2
	stale = issue(time.Second * 20)
	exec("UPDATE plugin_runtime_identities SET expires_at=now()-interval '1 second' WHERE instance_id='pri_new'")
	if _, e = g.UseHAP(ctx, keys, stale, id, s, "read"); e == nil {
		t.Fatal("expired runtime")
	}
	exec("UPDATE plugin_runtime_identities SET expires_at=now()+interval '5 minutes' WHERE instance_id='pri_new'")
	stale = issue(time.Second * 20)
	exec("DELETE FROM service_access WHERE id='a'")
	if _, e = g.UseHAP(ctx, keys, stale, id, s, "read"); e == nil {
		t.Fatal("removed access")
	}
	var n int
	if e = db.QueryRow("SELECT count(*) FROM service_access_credential_grants WHERE access_id='a'").Scan(&n); e != nil || n != 0 {
		t.Fatal("cascade")
	}
	t.Log("actual PG: one of 16 wins; owner, scope, operation, replay, expiry, rotation, revocation, generation and deletion all denied")
}
