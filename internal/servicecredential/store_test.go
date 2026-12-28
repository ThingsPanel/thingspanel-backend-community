package servicecredential

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"path/filepath"
	"regexp"
	"sync"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

type fixtureKeys struct{ key [32]byte }

func (k fixtureKeys) Current() (int, [32]byte, error) { return 1, k.key, nil }
func (k fixtureKeys) Lookup(v int) ([32]byte, error) {
	if v != 1 {
		return [32]byte{}, ErrUnavailable
	}
	return k.key, nil
}

var scope = Scope{"tenant-a", "access-a", "plugin-a", "netatmo-weather", "netatmo_oauth_v1"}
var initial = []byte(`{"access_token":"fixture-access-a","refresh_token":"fixture-refresh-a"}`)
var next = []byte(`{"access_token":"fixture-access-b","refresh_token":"fixture-refresh-b"}`)

// PostgreSQL numeric placeholders are positional; SQLite accepts ?NNN as positional.
var pgPlaceholder = regexp.MustCompile(`\$([0-9]+)`)

type sqliteExec struct{ *sql.DB }

func (d sqliteExec) ExecContext(ctx context.Context, q string, a ...any) (sql.Result, error) {
	return d.DB.ExecContext(ctx, pgPlaceholder.ReplaceAllString(q, "?$1"), a...)
}
func (d sqliteExec) QueryRowContext(ctx context.Context, q string, a ...any) *sql.Row {
	return d.DB.QueryRowContext(ctx, pgPlaceholder.ReplaceAllString(q, "?$1"), a...)
}

func setup(t *testing.T) (*sql.DB, *Store, fixtureKeys) {
	t.Helper()
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(t.TempDir(), "cred.db")+"?_busy_timeout=10000&_journal_mode=WAL")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	_, err = db.Exec(`CREATE TABLE service_access_credentials(access_id TEXT PRIMARY KEY,tenant_id TEXT,service_plugin_id TEXT,service_identifier TEXT,kind TEXT,revision INTEGER,key_version INTEGER,ciphertext BLOB,state TEXT,operation_id TEXT,claimed_at DATETIME,updated_at DATETIME)`)
	if err != nil {
		t.Fatal(err)
	}
	var keys fixtureKeys
	if _, err = rand.Read(keys.key[:]); err != nil {
		t.Fatal(err)
	}
	s := NewStore(sqliteExec{db}, keys)
	if err = s.Provision(context.Background(), scope, 0, initial); err != nil {
		t.Fatal(err)
	}
	return db, s, keys
}
func TestCipherScopeAndKey(t *testing.T) {
	db, s, keys := setup(t)
	ctx := context.Background()
	var blob []byte
	if err := db.QueryRow("SELECT ciphertext FROM service_access_credentials").Scan(&blob); err != nil {
		t.Fatal(err)
	}
	for _, p := range []Scope{
		{"tenant-b", scope.AccessID, scope.ServicePluginID, scope.ServiceIdentifier, scope.Kind},
		{scope.TenantID, "access-b", scope.ServicePluginID, scope.ServiceIdentifier, scope.Kind},
		{scope.TenantID, scope.AccessID, "plugin-b", scope.ServiceIdentifier, scope.Kind},
		{scope.TenantID, scope.AccessID, scope.ServicePluginID, "other", scope.Kind},
		{scope.TenantID, scope.AccessID, scope.ServicePluginID, scope.ServiceIdentifier, "other"},
	} {
		if _, err := s.box.open(p, 1, 1, blob); !errors.Is(err, ErrUnavailable) {
			t.Fatal("scope swap allowed")
		}
	}
	if _, err := s.box.open(scope, 2, 1, blob); !errors.Is(err, ErrUnavailable) {
		t.Fatal("revision swap allowed")
	}
	if _, err := s.box.open(scope, 1, 2, blob); !errors.Is(err, ErrUnavailable) {
		t.Fatal("key version swap allowed")
	}
	keys.key[0] ^= 1
	if _, _, err := NewStore(sqliteExec{db}, keys).ReadReady(ctx, scope); !errors.Is(err, ErrUnavailable) {
		t.Fatal("wrong key accepted")
	}
	blob[len(blob)-1] ^= 1
	if _, err := s.box.open(scope, 1, 1, blob); !errors.Is(err, ErrUnavailable) {
		t.Fatal("tamper accepted")
	}
}
func TestConcurrentClaimAndRevocationFence(t *testing.T) {
	_, s, _ := setup(t)
	ctx := context.Background()
	start := make(chan struct{})
	results := make(chan string, 16)
	errs := make(chan error, 16)
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); <-start; op, err := s.ClaimOAuth(ctx, scope, 1); results <- op; errs <- err }()
	}
	close(start)
	wg.Wait()
	close(results)
	close(errs)
	successes := 0
	var op string
	for v := range results {
		if v != "" {
			successes++
			op = v
		}
	}
	if successes != 1 {
		t.Fatalf("claim winners %d", successes)
	}
	for err := range errs {
		if err != nil && !errors.Is(err, ErrConflict) {
			t.Fatal(err)
		}
	}
	if _, _, err := s.ReadReady(ctx, scope); !errors.Is(err, ErrConflict) {
		t.Fatal("refreshing visible")
	}
	if err := s.CompleteOAuth(ctx, scope, 1, op, next); err != nil {
		t.Fatal(err)
	}
	if err := s.CompleteOAuth(ctx, scope, 1, op, initial); !errors.Is(err, ErrConflict) {
		t.Fatal("stale write accepted")
	}
	body, rev, err := s.ReadReady(ctx, scope)
	if err != nil || rev != 2 || string(body) != string(next) {
		t.Fatal("pair not atomic")
	}
	op, err = s.ClaimOAuth(ctx, scope, 2)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Revoke(ctx, scope, 2); err != nil {
		t.Fatal(err)
	}
	if err = s.CompleteOAuth(ctx, scope, 2, op, initial); !errors.Is(err, ErrConflict) {
		t.Fatal("revoked resurrected")
	}
}
func TestLostProviderResponse(t *testing.T) {
	_, s, _ := setup(t)
	ctx := context.Background()
	op, err := s.ClaimOAuth(ctx, scope, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.MarkUncertain(ctx, scope, 1, op); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ClaimOAuth(ctx, scope, 2); !errors.Is(err, ErrConflict) {
		t.Fatal("retry after uncertainty")
	}
	if err = s.CompleteOAuth(ctx, scope, 1, op, next); !errors.Is(err, ErrConflict) {
		t.Fatal("late response accepted")
	}
	if err = s.Provision(ctx, scope, 2, next); err != nil {
		t.Fatal(err)
	}
	if _, rev, err := s.ReadReady(ctx, scope); err != nil || rev != 3 {
		t.Fatal("reauthorization failed")
	}
}
func TestGrantAndOwner(t *testing.T) {
	now := time.Now()
	id := RuntimeIdentity{"instance", "plugin", scope.ServiceIdentifier, "", 1}
	g := Grant{scope, "instance", "plugin", "read", 1, now.Add(time.Second), false}
	if !MatchGrant(id, g, scope, "read", now) {
		t.Fatal("valid grant denied")
	}
	mismatched := id
	mismatched.TenantID = "tenant-b"
	if MatchGrant(mismatched, g, scope, "read", now) {
		t.Fatal("cross tenant")
	}
	mismatched = id
	mismatched.Generation = 2
	if MatchGrant(mismatched, g, scope, "read", now) {
		t.Fatal("stale generation")
	}
	mismatched = id
	mismatched.InstanceID = "other"
	if MatchGrant(mismatched, g, scope, "read", now) {
		t.Fatal("wrong instance")
	}
	mismatched = id
	mismatched.ServiceIdentifier = "different"
	if MatchGrant(mismatched, g, scope, "read", now) {
		t.Fatal("wrong service")
	}
	if MatchGrant(id, g, scope, "discover", now) || MatchGrant(id, g, scope, "read", now.Add(time.Second)) {
		t.Fatal("wrong scope/expired")
	}
	g.Used = true
	if MatchGrant(id, g, scope, "read", now) {
		t.Fatal("used grant")
	}
	if OwnerMayProvision("tenant-a", "SYS_ADMIN", false, scope) || OwnerMayProvision("tenant-b", "TENANT_ADMIN", false, scope) || OwnerMayProvision("tenant-a", "TENANT_ADMIN", true, scope) || !OwnerMayProvision("tenant-a", "TENANT_ADMIN", false, scope) {
		t.Fatal("owner scope")
	}
}
