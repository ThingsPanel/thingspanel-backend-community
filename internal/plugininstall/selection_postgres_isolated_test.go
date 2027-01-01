package plugininstall

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const selectionPGUser = "tp_selection_fixture"

// Deliberately unlike TEST_PG_SCHEMA_DSN: no supplied host, DSN, role, port
// or existing DB. Run only in an isolated Docker --network none fixture.
// Never connect this harness to a production database.
func selectionPGOpen(t *testing.T) *gorm.DB {
	t.Helper()
	if os.Getenv("TP_SELECTION_POSTGRES_LOCAL") != "isolated-container" {
		t.Skip("disposable no-network PostgreSQL fixture required")
	}
	name, pw := os.Getenv("TP_SELECTION_POSTGRES_DB"), os.Getenv("TP_SELECTION_POSTGRES_PASSWORD")
	if !regexp.MustCompile("^tp_sel_[a-f0-9]{12}$").MatchString(name) || !regexp.MustCompile("^[a-f0-9]{32}$").MatchString(pw) {
		t.Fatal("invalid disposable fixture identity")
	}
	dsn := fmt.Sprintf("host=127.0.0.1 port=5432 user=%s password=%s dbname=%s sslmode=disable connect_timeout=3", selectionPGUser, pw, name)
	db, err := gorm.Open(postgres.New(postgres.Config{DSN: dsn, PreferSimpleProtocol: true}), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatal("cannot connect to isolated synthetic PostgreSQL fixture")
	}
	conn, err := db.DB()
	if err != nil {
		t.Fatal("fixture database pool unavailable")
	}
	conn.SetMaxOpenConns(8)
	t.Cleanup(func() { _ = conn.Close() })
	var actual struct {
		DB      string
		Role    string
		Address string
	}
	if err = db.Raw("SELECT current_database() AS db, current_user AS role, host(inet_server_addr()) AS address").Scan(&actual).Error; err != nil || actual.DB != name || actual.Role != selectionPGUser || actual.Address != "127.0.0.1" {
		t.Fatal("refusing non-fixture database")
	}
	return db
}
func selectionExecDDL(t *testing.T, db *gorm.DB, path string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Exec(string(raw)).Error; err != nil {
		t.Fatalf("fixture DDL %s: %v", filepath.Base(path), err)
	}
}
func requirePGState(t *testing.T, err error, code string) {
	t.Helper()
	var pg *pgconn.PgError
	if !errors.As(err, &pg) || pg.Code != code {
		t.Fatalf("expected fixture SQLSTATE %s, got %v", code, err)
	}
}

func TestSelectionPostgresIsolatedSchemaAndLifecycle(t *testing.T) {
	ctx := context.Background()
	db := selectionPGOpen(t)
	// Empty uniquely named disposable database BEFORE any DDL. Refuse
	// accidentally reused fixtures instead of dropping/truncating anything.
	var tables int64
	if err := db.Raw("SELECT COUNT(*) FROM information_schema.tables WHERE table_schema='public'").Scan(&tables).Error; err != nil || tables != 0 {
		t.Fatal("fixture database is not empty; no DDL performed")
	}
	var version string
	if err := db.Raw("SHOW server_version").Scan(&version).Error; err != nil {
		t.Fatal(err)
	}
	t.Log("actual PostgreSQL server version:", version)
	selectionExecDDL(t, db, filepath.Join("..", "..", "sql", "34.sql"))
	legacy := Installation{ID: uuid.NewString(), TenantID: "synthetic-owner", PluginID: "sunspec", Generation: 4, CatalogVersion: "1.0.0", State: StateEnabled, Desired: DesiredEnabled, ConfigPublic: `{"SITE":"http://synthetic.invalid"}`, SecretKeys: `["OWNER_REFERENCE"]`, OpID: uuid.NewString()}
	if err := db.Create(&legacy).Error; err != nil {
		t.Fatal(err)
	}
	var before Installation
	if err := db.Take(&before, "id = ?", legacy.ID).Error; err != nil {
		t.Fatal(err)
	}
	path := filepath.Join("testdata", "selection_dialects", "postgres.sql")
	selectionExecDDL(t, db, path)
	selectionExecDDL(t, db, path) // additive and idempotent
	var after Installation
	if err := db.Take(&after, "id = ?", legacy.ID).Error; err != nil || !reflect.DeepEqual(before, after) {
		t.Fatal("additive DDL changed legacy row")
	}
	store := NewSelectionRepo(func() *gorm.DB { return db })
	s, err := store.Read(ctx, legacy.TenantID, legacy.ID)
	if err != nil || s.Active != nil || s.Pending != nil || s.Revision != 0 || s.InstallationGeneration != 4 {
		t.Fatal("legacy row fabricated selection")
	}
	// Independent connection pools; actual PostgreSQL installation-row lock
	// and pointer CAS must allow exactly one concurrent candidate.
	second := selectionPGOpen(t)
	secondStore := NewSelectionRepo(func() *gorm.DB { return second })
	stores := []*SelectionRepo{store, secondStore}
	p := proofFixture()
	p.Version = "2.0.0"
	var wg sync.WaitGroup
	type result struct {
		sel   *DurableSelection
		err   error
		input BeginSelection
	}
	res := make([]result, 8)
	start := make(chan struct{})
	for i := range res {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			in := BeginSelection{InstallationID: legacy.ID, OperationID: uuid.NewString(), ExpectedRevision: 0, PriorGeneration: 4, Generation: int64(5 + i), Proof: p}
			r, e := stores[i%len(stores)].beginUnadmitted(ctx, legacy.TenantID, in)
			res[i] = result{r, e, in}
		}(i)
	}
	close(start)
	wg.Wait()
	winner := -1
	for i, r := range res {
		if r.err == nil {
			if winner >= 0 {
				t.Fatal("two winners")
			}
			winner = i
		} else if !errors.Is(r.err, ErrSelectionConflict) {
			t.Fatalf("unexpected PostgreSQL contention error: %v", r.err)
		}
	}
	if winner < 0 {
		t.Fatal("no PostgreSQL CAS winner")
	}
	rec := res[winner].sel
	s, err = secondStore.Read(ctx, legacy.TenantID, legacy.ID)
	if err != nil || s.Revision != 1 || s.Pending == nil || s.Pending.ID != rec.ID || s.Pending.Proof != p || s.Active != nil || s.InstallationGeneration != 4 {
		t.Fatalf("independent readback %v %+v", err, s)
	}
	if err = db.Take(&after, "id = ?", legacy.ID).Error; err != nil || !reflect.DeepEqual(before, after) {
		t.Fatal("pending proof changed live legacy row")
	}
	// Close old pool and reopen, proving app restart durable proof readback.
	oldSQL, _ := db.DB()
	if err = oldSQL.Close(); err != nil {
		t.Fatal(err)
	}
	db = selectionPGOpen(t)
	store = NewSelectionRepo(func() *gorm.DB { return db })
	s, err = store.Read(ctx, legacy.TenantID, legacy.ID)
	if err != nil || s.Pending == nil || s.Pending.ProofSHA256 != rec.ProofSHA256 || s.Pending.OperationID != rec.OperationID {
		t.Fatal("reopen lost persisted proof")
	}
	again, err := store.beginUnadmitted(ctx, legacy.TenantID, res[winner].input)
	if err != nil || again.ID != rec.ID || again.State != SelectionPending {
		t.Fatal("exact replay failed", err)
	}
	var stored selectionRecord
	if err = db.Take(&stored, "id = ?", rec.ID).Error; err != nil {
		t.Fatal(err)
	}
	copy := stored
	copy.ID = uuid.NewString()
	copy.Generation += 20
	requirePGState(t, db.Create(&copy).Error, "23505") // operation uniqueness
	copy = stored
	copy.ID = uuid.NewString()
	copy.OperationID = uuid.NewString()
	requirePGState(t, db.Create(&copy).Error, "23505") // generation uniqueness
	copy = stored
	copy.ID = uuid.NewString()
	copy.OperationID = uuid.NewString()
	copy.Generation = copy.PriorGeneration
	requirePGState(t, db.Create(&copy).Error, "23514") // generation CHECK
	copy = stored
	copy.ID = uuid.NewString()
	copy.OperationID = uuid.NewString()
	copy.Generation += 20
	copy.AppliedReceiptSHA256 = strings.Repeat("a", 64)
	requirePGState(t, db.Create(&copy).Error, "23514") // state/receipt CHECK
	requirePGState(t, db.Model(&selectionHead{}).Where("installation_id = ?", legacy.ID).Update("revision", -1).Error, "23514")
	requirePGState(t, db.Model(&selectionHead{}).Where("installation_id = ?", legacy.ID).Update("active_id", rec.ID).Error, "23514")
	if _, err = store.CommitConfirmed(ctx, legacy.TenantID, cas(rec, 1), strings.Repeat("a", 64)); !errors.Is(err, ErrSelectionConflict) {
		t.Fatal("premature promotion accepted", err)
	}
	if _, err = store.CancelPending(ctx, "foreign", cas(rec, 1)); !errors.Is(err, ErrNotFound) {
		t.Fatal("foreign tenant cancel accepted", err)
	}
	// Only the test fixture simulates future observed enabled operation. No
	// Agent, engine, device or installation service invoked by these tests.
	f := &selectionDBFixture{db: db, store: store, row: legacy}
	simulateConfirmedFixture(t, f, rec)
	if _, err = store.CancelPending(ctx, legacy.TenantID, cas(rec, 1)); !errors.Is(err, ErrSelectionConflict) {
		t.Fatal("cancel after generation advanced", err)
	}
	active, err := store.CommitConfirmed(ctx, legacy.TenantID, cas(rec, 1), strings.Repeat("a", 64))
	if err != nil || active.State != SelectionActive {
		t.Fatalf("actual PG promote %v", err)
	}
	next := BeginSelection{InstallationID: legacy.ID, OperationID: uuid.NewString(), ExpectedRevision: 2, PriorGeneration: rec.Generation, Generation: rec.Generation + 30, Proof: p}
	pending, err := store.beginUnadmitted(ctx, legacy.TenantID, next)
	if err != nil {
		t.Fatal(err)
	}
	s, err = store.Read(ctx, legacy.TenantID, legacy.ID)
	if err != nil || s.Active.ID != rec.ID || s.Pending.ID != pending.ID {
		t.Fatal("pending changed active")
	}
	simulateConfirmedFixture(t, f, pending)
	if _, err = store.CommitConfirmed(ctx, legacy.TenantID, cas(pending, 3), strings.Repeat("b", 64)); err != nil {
		t.Fatal(err)
	}
	reopened := selectionPGOpen(t)
	reopenedStore := NewSelectionRepo(func() *gorm.DB { return reopened })
	s, err = reopenedStore.Read(ctx, legacy.TenantID, legacy.ID)
	if err != nil || s.Revision != 4 || s.Pending != nil || s.Active.ID != pending.ID || s.Active.Proof != p {
		t.Fatal("active restart proof lost")
	}
	old, err := reopenedStore.ReadOperation(ctx, legacy.TenantID, legacy.ID, rec.OperationID)
	if err != nil || old.State != SelectionRetired || old.Proof != rec.Proof {
		t.Fatal("old proof lost")
	}
	// Force head CAS failure after insert; transaction must roll back both
	// the newly created head and record without changing the legacy row.
	other := legacy
	other.ID = uuid.NewString()
	other.TenantID = "synthetic-rollback"
	other.OpID = uuid.NewString()
	if err = db.Create(&other).Error; err != nil {
		t.Fatal(err)
	}
	forced := errors.New("fixture rollback")
	if err = db.Callback().Update().Before("gorm:update").Register("selection:fixture-rollback", func(tx *gorm.DB) {
		if tx.Statement.Table == "plugin_install_selection_heads" {
			tx.AddError(forced)
		}
	}); err != nil {
		t.Fatal(err)
	}
	_, err = store.beginUnadmitted(ctx, other.TenantID, BeginSelection{InstallationID: other.ID, OperationID: uuid.NewString(), PriorGeneration: 4, Generation: 5, Proof: p})
	if !errors.Is(err, forced) {
		t.Fatalf("forced rollback %v", err)
	}
	var count int64
	if err = db.Model(&selectionRecord{}).Where("installation_id = ?", other.ID).Count(&count).Error; err != nil || count != 0 {
		t.Fatal("orphan selection")
	}
	if err = db.Model(&selectionHead{}).Where("installation_id = ?", other.ID).Count(&count).Error; err != nil || count != 0 {
		t.Fatal("orphan head")
	}
	t.Log("PASS actual additive PostgreSQL DDL twice; legacy unchanged; independent connection restart and concurrent row-lock CAS; operation/generation UNIQUE and CHECK constraints; rollback; active/pending/retired proof")
}
