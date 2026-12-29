package servicecredential

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestCredentialMaintenancePG(t *testing.T) {
	dsn := os.Getenv("TP_CREDENTIAL_MAINTENANCE_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("fresh isolated PG required")
	}
	if !strings.Contains(dsn, "host=127.0.0.1") || !strings.Contains(dsn, "dbname=credential_maintenance_fixture") {
		t.Fatal("fresh local fixture required")
	}
	db, e := sql.Open("pgx", dsn)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	ctx := context.Background()
	var occupied bool
	if e = db.QueryRow("SELECT EXISTS(SELECT 1 FROM pg_tables WHERE schemaname='public')").Scan(&occupied); e != nil || occupied {
		t.Fatal("fresh database required")
	}
	for _, f := range []string{"official_service_access_prefix.sql", "private_credentials.candidate.sql", "official_runtime_identity.sql", "private_grants.candidate.sql"} {
		raw, e := os.ReadFile("testdata/" + f)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = db.Exec(string(raw)); e != nil {
			t.Fatal(e)
		}
	}
	for _, q := range []string{"INSERT INTO service_plugins(id,name,service_identifier,service_type,create_at,update_at) VALUES('p','fixture','netatmo-weather',2,now(),now())", "INSERT INTO service_access(id,name,service_plugin_id,voucher,tenant_id,create_at,update_at) VALUES('a','fixture','p','ref','tenant-a',now(),now()),('b','fixture2','p','ref','tenant-b',now(),now()),('c','fixture3','p','ref','tenant-b',now(),now())", "INSERT INTO plugin_runtime_identities(instance_id,plugin_instance,service_identifier,tenant_id,generation,secret_sha256,expires_at) VALUES('pri_fixture','instance','netatmo-weather','',1,repeat('a',64),now()+interval '10 minutes')"} {
		if _, e = db.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	a := Scope{"tenant-a", "a", "p", "netatmo-weather", "netatmo_oauth_v1"}
	b := Scope{"tenant-b", "b", "p", "netatmo-weather", "netatmo_oauth_v1"}
	c := Scope{"tenant-b", "c", "p", "netatmo-weather", "netatmo_oauth_v1"}
	id := RuntimeIdentity{"pri_fixture", "instance", "netatmo-weather", "", 1}
	old, _, keys := makeRing(t, 1, nil)
	next, _, _ := makeRing(t, 2, keys)
	raw, _ := json.Marshal(netatmoPair{"fixture-access-old", "fixture-refresh-old", time.Now().Add(time.Hour), []string{"read_station"}})
	s := NewStore(db, old)
	for _, p := range []Scope{a, b, c} {
		if e = s.Provision(ctx, p, 0, raw); e != nil {
			t.Fatal(e)
		}
	}
	g := NewGrantStore(db)
	grant, e := g.IssueForOwner(ctx, a.TenantID, "TENANT_ADMIN", false, id, a, "read", 30*time.Second)
	if e != nil {
		t.Fatal(e)
	}
	for _, p := range []Scope{b, c} {
		if _, e = s.ClaimOAuth(ctx, p, 1); e != nil {
			t.Fatal(e)
		}
	}
	// Mark only fixture b's already committed provider operation abandoned.
	if _, e = db.Exec("UPDATE service_access_credentials SET claimed_at=clock_timestamp()-interval '5 minutes' WHERE access_id='b'"); e != nil {
		t.Fatal(e)
	}
	if _, e = RewrapReadyCredential(ctx, db, next, b, 1); !errors.Is(e, ErrConflict) {
		t.Fatal("refreshing key rotation allowed")
	}
	var wg sync.WaitGroup
	counts := make(chan int64, 8)
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); n, e := SweepAbandonedOAuth(ctx, db, time.Minute, 1); counts <- n; errs <- e }()
	}
	wg.Wait()
	close(counts)
	close(errs)
	var count int64
	for n := range counts {
		count += n
	}
	for e := range errs {
		if e != nil {
			t.Fatal(e)
		}
	}
	if count != 1 {
		t.Fatal("sweep double claim or fresh claim reset")
	}
	var state string
	var rev int64
	var blob []byte
	if e = db.QueryRow("SELECT state,revision,ciphertext FROM service_access_credentials WHERE access_id='b'").Scan(&state, &rev, &blob); e != nil || state != "reauthorize" || rev != 2 || blob != nil {
		t.Fatal("abandoned OAuth not fenced")
	}
	if _, e = s.ClaimOAuth(ctx, b, 1); e == nil {
		t.Fatal("old refresh retry permitted")
	}
	if e = s.CompleteOAuth(ctx, b, 1, "wrong", raw); e == nil {
		t.Fatal("late response permitted")
	}
	if e = db.QueryRow("SELECT state FROM service_access_credentials WHERE access_id='c'").Scan(&state); e != nil || state != "refreshing" {
		t.Fatal("fresh claim changed")
	}
	if rev, e = RewrapReadyCredential(ctx, db, next, a, 1); e != nil || rev != 2 {
		t.Fatal("rewrap failed", e)
	}
	actual, rev, e := NewStore(db, next).ReadReady(ctx, a)
	if e != nil || rev != 2 || string(actual) != string(raw) {
		t.Fatal("rotated ciphertext lost")
	}
	if _, _, e = s.ReadReady(ctx, a); e == nil {
		t.Fatal("old keyring could read new ciphertext")
	}
	// The single-use grant carries the old revision; rewrap must deny it.
	tx, e := db.BeginTx(ctx, nil)
	if e != nil {
		t.Fatal(e)
	}
	if e = consumeInTx(ctx, tx, grant, id, a, "read"); e == nil {
		t.Fatal("old grant survived rewrap")
	}
	_ = tx.Rollback()
	if _, e = RewrapReadyCredential(ctx, db, old, a, 2); e == nil {
		t.Fatal("key version downgrade permitted")
	}
	if rev, e = RewrapReadyCredential(ctx, db, next, a, 2); e != nil || rev != 2 {
		t.Fatal("idempotent current version rewrap")
	}
	if _, e = RewrapReadyCredential(ctx, db, next, a, 1); !errors.Is(e, ErrConflict) {
		t.Fatal("stale rewrap unexpectedly permitted")
	}
	t.Log("PASS real PG bounded concurrent abandoned-claim fencing, no retry/late resurrection, keyring version migration and old grant rejection")
}
