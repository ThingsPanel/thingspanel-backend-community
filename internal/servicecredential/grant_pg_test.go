package servicecredential

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"fmt"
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
	for _, f := range []string{"official_service_access_prefix.sql", "private_credentials.candidate.sql", "official_runtime_identity.sql", "private_grants.candidate.sql", "official_owner_scope.sql"} {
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
	exec("INSERT INTO plugin_runtime_identities(instance_id,plugin_instance,service_identifier,tenant_id,generation,secret_sha256,expires_at) VALUES('pri_fixture','homekit-controller','homekit-controller','',1,repeat('a',64),now()+interval '10 minutes'),('pri_b','homekit-controller','homekit-controller','tenant-b',1,repeat('b',64),now()+interval '10 minutes')")
	seedOwnerFixture(t, db, "homekit-controller")
	exec("INSERT INTO plugin_installations(id,tenant_id,plugin_id,state,desired,health,generation,created_at,updated_at) VALUES('install-b','tenant-b','homekit-controller','enabled','enabled','ok',1,now(),now())")
	var keys fixtureKeys
	if _, e = rand.Read(keys.key[:]); e != nil {
		t.Fatal(e)
	}
	s := Scope{"tenant-a", "a", "p", "homekit-controller", "hap_ip_v1"}
	other := Scope{"tenant-b", "b", "p", "homekit-controller", "hap_ip_v1"}
	id := RuntimeIdentity{"pri_fixture", "homekit-controller", "homekit-controller", "", 1}
	different := RuntimeIdentity{"pri_b", "homekit-controller", "homekit-controller", "tenant-b", 1}
	store := NewStore(db, keys)
	for _, p := range []Scope{s, other} {
		if e = store.Provision(ctx, p, 0, []byte(`{"fixture":"only-test"}`)); e != nil {
			t.Fatal(e)
		}
	}
	g := NewGrantStore(db)
	issue := func(ttl time.Duration) string {
		t.Helper()
		issued, e := g.IssueForOwner(ctx, fixtureOwner(s.TenantID), s.AccessID, "read", ttl)
		if e != nil {
			t.Fatal(e)
		}
		if issued.Identity != id || issued.Scope != s {
			t.Fatal("scope not resolved from exact rows")
		}
		return issued.raw
	}
	for _, owner := range []OwnerPrincipal{
		fixtureOwner("tenant-b"), {UserID: "owner-a", TenantID: "tenant-a", Authority: "SYS_ADMIN", ExpiresAt: time.Now().Add(time.Hour)},
		{UserID: "owner-a", TenantID: "tenant-a", Authority: "TENANT_ADMIN", Delegated: true, ExpiresAt: time.Now().Add(time.Hour)},
		{UserID: "missing", TenantID: "tenant-a", Authority: "TENANT_ADMIN", ExpiresAt: time.Now().Add(time.Hour)},
		{UserID: "owner-a", TenantID: "tenant-a", Authority: "TENANT_ADMIN", AuthVersion: 1, ExpiresAt: time.Now().Add(time.Hour)},
		{UserID: "owner-a", TenantID: "tenant-a", Authority: "TENANT_ADMIN", ExpiresAt: time.Now().Add(-time.Minute)},
	} {
		if issued, e := g.IssueForOwner(ctx, owner, s.AccessID, "read", time.Second); e == nil || issued.raw != "" {
			t.Fatal("issuer bypass")
		}
	}
	// A live runtime cannot bypass installation state or health, and owner
	// revocation or installation disablement fences already issued handles.
	exec("UPDATE plugin_installations SET health='error' WHERE id='install-homekit-controller'")
	if issued, e := g.IssueForOwner(ctx, fixtureOwner("tenant-a"), s.AccessID, "read", time.Second); e == nil || issued.raw != "" {
		t.Fatal("unhealthy installation issued grant")
	}
	exec("UPDATE plugin_installations SET health='ok' WHERE id='install-homekit-controller'")
	off := issue(20 * time.Second)
	exec("UPDATE plugin_installations SET desired='disabled' WHERE id='install-homekit-controller'")
	if v, e := g.useFixtureHAP(ctx, keys, off, id, s, "read"); e == nil || v != nil {
		t.Fatal("disabled install permitted")
	}
	exec("UPDATE plugin_installations SET desired='enabled' WHERE id='install-homekit-controller'")
	// Auth version increments on changed owner account; no stale actor grant.
	staleOwner := issue(20 * time.Second)
	exec("UPDATE users SET status='F' WHERE id='owner-a'")
	if v, e := g.useFixtureHAP(ctx, keys, staleOwner, id, s, "read"); e == nil || v != nil {
		t.Fatal("frozen owner permitted")
	}
	if issued, e := g.IssueForOwner(ctx, fixtureOwner("tenant-a"), s.AccessID, "read", time.Second); e == nil || issued.raw != "" {
		t.Fatal("frozen owner issued grant")
	}
	exec("UPDATE users SET status='N',auth_version=1 WHERE id='owner-a'")
	if v, e := g.useFixtureHAP(ctx, keys, staleOwner, id, s, "read"); e == nil || v != nil {
		t.Fatal("stale owner grant permitted")
	}
	exec("UPDATE users SET auth_version=0 WHERE id='owner-a'") // isolated fixture reset only

	raw := issue(20 * time.Second)
	if _, e = g.useFixtureHAP(ctx, keys, raw, id, other, "read"); e == nil {
		t.Fatal("cross tenant")
	}
	if _, e = g.useFixtureHAP(ctx, keys, raw, different, s, "read"); e == nil {
		t.Fatal("wrong identity")
	}
	if _, e = g.useFixtureHAP(ctx, keys, raw, id, s, "discover"); e == nil {
		t.Fatal("wrong operation")
	}
	if _, e = g.useFixtureHAP(ctx, keys, strings.Repeat("0", 64), id, s, "read"); e == nil {
		t.Fatal("unknown grant")
	}
	var hash string
	if e = db.QueryRow("SELECT grant_sha256 FROM service_access_credential_grants WHERE grant_sha256=$1", func() string { h, _ := grantHash(raw); return h }()).Scan(&hash); e != nil || hash == raw {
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
			b, e := g.useFixtureHAP(ctx, keys, raw, id, s, "read")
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
	if _, e = g.useFixtureHAP(ctx, keys, raw, id, s, "read"); e == nil {
		t.Fatal("replay")
	}
	expired := issue(time.Millisecond)
	time.Sleep(30 * time.Millisecond)
	if _, e = g.useFixtureHAP(ctx, keys, expired, id, s, "read"); e == nil {
		t.Fatal("expired")
	}
	stale := issue(time.Second * 20)
	if e = store.Provision(ctx, s, 1, []byte(`{"fixture":"new"}`)); e != nil {
		t.Fatal(e)
	}
	if _, e = g.useFixtureHAP(ctx, keys, stale, id, s, "read"); e == nil {
		t.Fatal("stale revision")
	}
	stale = issue(time.Second * 20)
	if e = store.Revoke(ctx, s, 2); e != nil {
		t.Fatal(e)
	}
	if _, e = g.useFixtureHAP(ctx, keys, stale, id, s, "read"); e == nil {
		t.Fatal("revoked credential")
	}
	if e = store.Provision(ctx, s, 3, []byte(`{"fixture":"new2"}`)); e != nil {
		t.Fatal(e)
	}
	stale = issue(time.Second * 20)
	exec("UPDATE plugin_runtime_identities SET revoked_at=now() WHERE instance_id='pri_fixture'")
	if _, e = g.useFixtureHAP(ctx, keys, stale, id, s, "read"); e == nil {
		t.Fatal("revoked runtime")
	}
	// Setup isolated fixture deliberately simulates corrupted legacy row without revoke.
	exec("UPDATE plugin_runtime_identities SET revoked_at=NULL WHERE instance_id='pri_fixture'")
	stale = issue(time.Second * 20)
	exec("INSERT INTO plugin_runtime_identities(instance_id,plugin_instance,service_identifier,tenant_id,generation,secret_sha256,expires_at) VALUES('pri_new','homekit-controller','homekit-controller','',2,repeat('d',64),now()+interval '5 minutes')")
	if _, e = g.useFixtureHAP(ctx, keys, stale, id, s, "read"); e == nil {
		t.Fatal("superseded runtime")
	}
	id.InstanceID = "pri_new"
	id.Generation = 2
	exec("UPDATE plugin_installations SET generation=2 WHERE id='install-homekit-controller'")
	stale = issue(time.Second * 20)
	exec("UPDATE plugin_runtime_identities SET expires_at=now()-interval '1 second' WHERE instance_id='pri_new'")
	if _, e = g.useFixtureHAP(ctx, keys, stale, id, s, "read"); e == nil {
		t.Fatal("expired runtime")
	}
	exec("UPDATE plugin_runtime_identities SET expires_at=now()+interval '5 minutes' WHERE instance_id='pri_new'")
	stale = issue(time.Second * 20)
	exec("DELETE FROM service_access WHERE id='a'")
	if _, e = g.useFixtureHAP(ctx, keys, stale, id, s, "read"); e == nil {
		t.Fatal("removed access")
	}
	var n int
	if e = db.QueryRow("SELECT count(*) FROM service_access_credential_grants WHERE access_id='a'").Scan(&n); e != nil || n != 0 {
		t.Fatal("cascade")
	}
	t.Log("actual PG: current tenant owner and enabled exact runtime derived in transaction; frozen/version-changed issuer, unhealthy/disabled install denied; one of 16 wins; owner, scope, operation, replay, expiry, rotation, revocation, generation and deletion all denied")
}

// UseHAP authorizes exactly one in-memory HAP record read. No Netatmo refresh
// token can pass this method. Never retry after an indeterminate commit, and
// never expose keys to untrusted clients. Revocation controls future grants,
// not secrets already delivered to a trusted runtime.
func (g *GrantStore) useFixtureHAP(ctx context.Context, keys KeyProvider, raw string, id RuntimeIdentity, s Scope, operation string) ([]byte, error) {
	if s.Kind != "hap_ip_v1" || g.db == nil {
		return nil, ErrDenied
	}
	tx, e := g.db.BeginTx(ctx, nil)
	if e != nil {
		return nil, ErrUnavailable
	}
	defer tx.Rollback()
	if e = consumeInTx(ctx, tx, raw, id, s, operation); e != nil {
		return nil, e
	}
	body, _, e := NewStore(tx, keys).ReadReady(ctx, s)
	if e != nil {
		return nil, e
	}
	if e = tx.Commit(); e != nil {
		clear(body)
		return nil, ErrUnavailable
	}
	return body, nil
}

func fixtureOwner(tenant string) OwnerPrincipal {
	id := "owner-a"
	if tenant == "tenant-b" {
		id = "owner-b"
	}
	return OwnerPrincipal{UserID: id, TenantID: tenant, Authority: "TENANT_ADMIN", ExpiresAt: time.Now().Add(time.Hour)}
}
func seedInstallFixture(t *testing.T, db *sql.DB, service string) {
	t.Helper()
	if _, e := db.Exec("INSERT INTO plugin_installations(id,tenant_id,plugin_id,state,desired,health,generation,created_at,updated_at) VALUES($1,'',$2,'enabled','enabled','ok',1,now(),now())", "install-"+service, service); e != nil {
		t.Fatal(e)
	}
}
func seedOwnerFixture(t *testing.T, db *sql.DB, service string) {
	t.Helper()
	for _, tenant := range []string{"tenant-a", "tenant-b"} {
		id := fixtureOwner(tenant).UserID
		if _, e := db.Exec("INSERT INTO users(id,phone_number,email,status,authority,password,tenant_id) VALUES($1,'fixture',$2,'N','TENANT_ADMIN','unused-test',$3)", id, id+"@fixture.invalid", tenant); e != nil {
			t.Fatal(e)
		}
	}
	seedInstallFixture(t, db, service)
}

func TestIssuedGrantRedaction(t *testing.T) {
	g := IssuedGrant{raw: "fixture-not-a-real-grant", Scope: Scope{TenantID: "private-tenant"}}
	for _, v := range []any{g, &g} {
		for _, format := range []string{"%v", "%+v", "%#v", "%s"} {
			if got := fmt.Sprintf(format, v); strings.Contains(got, g.raw) || strings.Contains(got, g.Scope.TenantID) {
				t.Fatal("grant emitted in log")
			}
		}
		if b, e := json.Marshal(v); e == nil || b != nil {
			t.Fatal("grant serialized")
		}
	}
}
