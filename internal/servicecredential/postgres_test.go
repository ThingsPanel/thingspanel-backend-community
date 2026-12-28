package servicecredential

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	_ "github.com/jackc/pgx/v5/stdlib"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// Explicit opt-in only, intended for isolated disposable localhost DB. Never reset a DB.
func TestPostgresMigrationCAS(t *testing.T) {
	dsn := os.Getenv("TP_CREDENTIAL_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("dedicated disposable PostgreSQL DSN not configured")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	var version string
	if err = db.QueryRow("SELECT version()").Scan(&version); err != nil {
		t.Fatal(err)
	}
	t.Log(version)
	// Require empty database, rather than deleting existing schemas.
	var occupied bool
	if err = db.QueryRow("SELECT EXISTS(SELECT 1 FROM pg_tables WHERE schemaname='public')").Scan(&occupied); err != nil || occupied {
		t.Fatal("requires empty disposable fixture DB")
	}
	for _, f := range []string{"testdata/official_service_access_prefix.sql", "testdata/private_credentials.candidate.sql"} {
		data, e := os.ReadFile(filepath.Clean(f))
		if e != nil {
			t.Fatal(e)
		}
		if _, e = db.ExecContext(ctx, string(data)); e != nil {
			t.Fatal(e)
		}
	}
	_, err = db.Exec("INSERT INTO service_plugins(id,name,service_identifier,service_type,create_at,update_at) VALUES('plugin-a','fixture','netatmo-weather',2,now(),now())")
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec("INSERT INTO service_access(id,name,service_plugin_id,voucher,tenant_id,create_at,update_at) VALUES('access-a','fixture','plugin-a','non-secret-ref','tenant-a',now(),now())")
	if err != nil {
		t.Fatal(err)
	}
	var keys fixtureKeys
	if _, err = rand.Read(keys.key[:]); err != nil {
		t.Fatal(err)
	}
	s := NewStore(db, keys)
	p := scope
	bad := p
	bad.TenantID = "tenant-b"
	if err = s.Provision(ctx, bad, 0, initial); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("expected FK denial: %v", err)
	}
	if err = s.Provision(ctx, p, 0, initial); err != nil {
		t.Fatal(err)
	}
	if err = s.Provision(ctx, p, 0, initial); !errors.Is(err, ErrConflict) {
		t.Fatal("duplicate provisioning")
	}
	// Actual explicit database transactions and row contention.
	start := make(chan struct{})
	out := make(chan string, 16)
	errs := make(chan error, 16)
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			tx, e := db.BeginTx(ctx, nil)
			if e != nil {
				out <- ""
				errs <- e
				return
			}
			op, e := NewStore(tx, keys).ClaimOAuth(ctx, p, 1)
			if e == nil {
				e = tx.Commit()
			} else {
				_ = tx.Rollback()
			}
			out <- op
			errs <- e
		}()
	}
	close(start)
	wg.Wait()
	close(out)
	close(errs)
	var op string
	winners := 0
	for v := range out {
		if v != "" {
			winners++
			op = v
		}
	}
	for e := range errs {
		if e != nil && !errors.Is(e, ErrConflict) {
			t.Fatal(e)
		}
	}
	if winners != 1 {
		t.Fatalf("winners=%d", winners)
	}
	t.Log("16 concurrent PostgreSQL transactions: 1 claim winner")
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if e := NewStore(tx, keys).CompleteOAuth(ctx, p, 1, op, next); e != nil {
		_ = tx.Rollback()
		t.Fatal(e)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	got, rev, err := s.ReadReady(ctx, p)
	if err != nil || string(got) != string(next) || rev != 2 {
		t.Fatal("atomic pair failure")
	}
	// Revocation during an in-flight refresh fences old worker.
	op, err = s.ClaimOAuth(ctx, p, 2)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Revoke(ctx, p, 2); err != nil {
		t.Fatal(err)
	}
	if err = s.CompleteOAuth(ctx, p, 2, op, initial); !errors.Is(err, ErrConflict) {
		t.Fatal("revocation fence")
	}
	if err = s.Provision(ctx, p, 3, initial); err != nil {
		t.Fatal(err)
	}
	op, err = s.ClaimOAuth(ctx, p, 4)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.MarkUncertain(ctx, p, 4, op); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ClaimOAuth(ctx, p, 5); !errors.Is(err, ErrConflict) {
		t.Fatal("retry after uncertain")
	}
	if err = s.CompleteOAuth(ctx, p, 4, op, next); !errors.Is(err, ErrConflict) {
		t.Fatal("late provider result")
	}
	if err = s.Provision(ctx, p, 5, next); err != nil {
		t.Fatal(err)
	}
	var cipher []byte
	if err = db.QueryRow("SELECT ciphertext FROM service_access_credentials WHERE access_id='access-a'").Scan(&cipher); err != nil {
		t.Fatal(err)
	}
	if _, err = s.box.open(bad, 6, 1, cipher); !errors.Is(err, ErrUnavailable) {
		t.Fatal("AAD cross tenant")
	}
	if _, err = db.Exec("UPDATE service_access_credentials SET tenant_id='tenant-b' WHERE access_id='access-a'"); err == nil {
		t.Fatal("FK cross tenant update accepted")
	}
	if _, err = db.Exec("DELETE FROM service_access WHERE id='access-a'"); err != nil {
		t.Fatal(err)
	}
	var remaining int
	if err = db.QueryRow("SELECT count(*) FROM service_access_credentials").Scan(&remaining); err != nil || remaining != 0 {
		t.Fatal("cascade secret deletion failed")
	}
	t.Log("actual official source-derived access schema + migration; FK, CAS rotation, revocation, uncertain result, AAD, delete cascade PASS")
}
