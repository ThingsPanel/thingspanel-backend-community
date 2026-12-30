package plugininstall

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type selectionDBFixture struct {
	path  string
	db    *gorm.DB
	store *SelectionRepo
	row   Installation
}

func openSelectionTestDB(t *testing.T, path string) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	// Single connection only in this test DB makes SQLite fixture writes
	// deterministic. Production PostgreSQL/MySQL locking is not asserted.
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	return db
}
func newSelectionDB(t *testing.T, legacyGeneration int64) *selectionDBFixture {
	t.Helper()
	path := filepath.Join(t.TempDir(), "selection.sqlite")
	db := openSelectionTestDB(t, path)
	if err := db.AutoMigrate(&Installation{}, &Event{}); err != nil {
		t.Fatal(err)
	}
	row := Installation{ID: uuid.NewString(), TenantID: "owner-a", PluginID: "sunspec", State: StateEnabled, Desired: DesiredEnabled, Generation: legacyGeneration, CatalogVersion: "1.0.0", ConfigPublic: `{"SITE_BASE_URL":"http://existing"}`, SecretKeys: `["OWNER_REFERENCE"]`, OpID: uuid.NewString()}
	if err := db.Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	// Additive tables only, explicit provisioning in the disposable test DB.
	if err := db.AutoMigrate(&selectionHead{}, &selectionRecord{}); err != nil {
		t.Fatal(err)
	}
	return &selectionDBFixture{path, db, NewSelectionRepo(func() *gorm.DB { return db }), row}
}
func makeBegin(f *selectionDBFixture, rev, prior, generation int64, p SignedEntryProof) BeginSelection {
	return BeginSelection{InstallationID: f.row.ID, OperationID: uuid.NewString(), ExpectedRevision: rev, PriorGeneration: prior, Generation: generation, Proof: p}
}
func cas(r *DurableSelection, rev int64) SelectionCAS {
	return SelectionCAS{InstallationID: r.InstallationID, SelectionID: r.ID, OperationID: r.OperationID, ExpectedRevision: rev, Generation: r.Generation, ProofSHA256: r.ProofSHA256}
}
func simulateConfirmedFixture(t *testing.T, f *selectionDBFixture, r *DurableSelection) {
	t.Helper()
	// This simulates independently observed future orchestration in test DB
	// only, not an actual Agent activation or production engine mutation.
	if err := f.db.Model(&Installation{}).Where("id = ?", f.row.ID).Updates(map[string]any{"generation": r.Generation, "catalog_version": r.Proof.Version, "op_id": r.OperationID, "state": StateEnabled}).Error; err != nil {
		t.Fatal(err)
	}
}
func mustSnapshot(t *testing.T, f *selectionDBFixture) SelectionSnapshot {
	t.Helper()
	s, err := f.store.Read(context.Background(), f.row.TenantID, f.row.ID)
	if err != nil {
		t.Fatal(err)
	}
	return s
}
func countRows(t *testing.T, db *gorm.DB, model any) int64 {
	t.Helper()
	var n int64
	if err := db.Model(model).Count(&n).Error; err != nil {
		t.Fatal(err)
	}
	return n
}

func TestDurableSelectionLegacyReadAndRestartExactProof(t *testing.T) {
	ctx := context.Background()
	f := newSelectionDB(t, 4)
	s := mustSnapshot(t, f)
	if s.Revision != 0 || s.InstallationGeneration != 4 || s.Active != nil || s.Pending != nil || countRows(t, f.db, &selectionHead{}) != 0 {
		t.Fatal("legacy read fabricated selection")
	}
	p := proofFixture()
	p.Version = "2.0.0"
	in := makeBegin(f, 0, 4, 5, p)
	rec, err := f.store.Begin(ctx, f.row.TenantID, in)
	if err != nil {
		t.Fatal(err)
	}
	if rec.State != SelectionPending || rec.Proof != p || rec.PriorGeneration != 4 || rec.Generation != 5 {
		t.Fatalf("wrong pending %+v", rec)
	}
	s = mustSnapshot(t, f)
	if s.Revision != 1 || s.Active != nil || s.Pending.ID != rec.ID || s.InstallationGeneration != 4 {
		t.Fatalf("wrong pending head %+v", s)
	}
	// New repository and DB connection emulate restart; no migration or
	// cached catalog lookup required to read exact immutable proof.
	sqlDB, _ := f.db.DB()
	if err := sqlDB.Close(); err != nil {
		t.Fatal(err)
	}
	f.db = openSelectionTestDB(t, f.path)
	f.store = NewSelectionRepo(func() *gorm.DB { return f.db })
	s = mustSnapshot(t, f)
	if s.Pending.Proof != p || s.Pending.ProofSHA256 != rec.ProofSHA256 || s.Pending.OperationID != in.OperationID || s.Revision != 1 {
		t.Fatal("restart lost exact selection")
	}
	replay, err := f.store.Begin(ctx, f.row.TenantID, in)
	if err != nil || replay.ID != rec.ID || replay.State != SelectionPending || countRows(t, f.db, &selectionRecord{}) != 1 || mustSnapshot(t, f).Revision != 1 {
		t.Fatalf("exact replay changed durable record %+v %v", replay, err)
	}
	var before Installation
	if err = f.db.Take(&before, "id = ?", f.row.ID).Error; err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before.ConfigPublic, f.row.ConfigPublic) || before.SecretKeys != f.row.SecretKeys || before.Generation != 4 || before.State != StateEnabled || before.CatalogVersion != "1.0.0" || before.OpID != f.row.OpID {
		t.Fatal("legacy installation mutated")
	}
}

func TestDurableSelectionCASConflictAndTenantIsolation(t *testing.T) {
	ctx := context.Background()
	f := newSelectionDB(t, 1)
	p := proofFixture()
	in := makeBegin(f, 0, 1, 2, p)
	rec, err := f.store.Begin(ctx, f.row.TenantID, in)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []BeginSelection{
		func() BeginSelection { v := in; v.Proof.Version = "2.0.0"; return v }(),
		func() BeginSelection { v := in; v.Generation++; return v }(),
		makeBegin(f, 0, 1, 3, p),
		makeBegin(f, 1, 1, 3, p),
		makeBegin(f, 1, 0, 3, p),
	} {
		if _, err = f.store.Begin(ctx, f.row.TenantID, v); !errors.Is(err, ErrSelectionConflict) {
			t.Fatalf("conflict accepted: %v", err)
		}
	}
	if _, err = f.store.Read(ctx, "foreign", f.row.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign read %v", err)
	}
	if _, err = f.store.ReadOperation(ctx, "foreign", f.row.ID, rec.OperationID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign operation read %v", err)
	}
	if _, err = f.store.Begin(ctx, "foreign", in); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign begin %v", err)
	}
	if _, err = f.store.CancelPending(ctx, "foreign", cas(rec, 1)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign cancel %v", err)
	}
	if _, err = f.store.CommitConfirmed(ctx, "foreign", cas(rec, 1), strings.Repeat("a", 64)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign promote %v", err)
	}
	for _, mutate := range []func(*SelectionCAS){
		func(c *SelectionCAS) { c.OperationID = uuid.NewString() },
		func(c *SelectionCAS) { c.Generation++ },
		func(c *SelectionCAS) { c.ExpectedRevision = 0 },
		func(c *SelectionCAS) { c.ProofSHA256 = strings.Repeat("f", 64) },
	} {
		c := cas(rec, 1)
		mutate(&c)
		if _, err = f.store.CancelPending(ctx, f.row.TenantID, c); !errors.Is(err, ErrSelectionConflict) {
			t.Fatalf("wrong CAS cancel %v", err)
		}
	}
	if countRows(t, f.db, &selectionRecord{}) != 1 || mustSnapshot(t, f).Pending.ID != rec.ID {
		t.Fatal("rejected mutation changed durable state")
	}
}

func TestDurableSelectionCommitCancelAndOldProofRetention(t *testing.T) {
	ctx := context.Background()
	f := newSelectionDB(t, 0)
	receipt := strings.Repeat("e", 64)
	first, err := f.store.Begin(ctx, f.row.TenantID, makeBegin(f, 0, 0, 1, proofFixture()))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.store.CommitConfirmed(ctx, f.row.TenantID, cas(first, 1), receipt); !errors.Is(err, ErrSelectionConflict) {
		t.Fatal("promotion before actual generation", err)
	}
	simulateConfirmedFixture(t, f, first)
	if _, err = f.store.CancelPending(ctx, f.row.TenantID, cas(first, 1)); !errors.Is(err, ErrSelectionConflict) {
		t.Fatal("cancel after generation advanced", err)
	}
	// Same generation/version but wrong operation must not promote.
	if err = f.db.Model(&Installation{}).Where("id = ?", f.row.ID).Update("op_id", uuid.NewString()).Error; err != nil {
		t.Fatal(err)
	}
	if _, err = f.store.CommitConfirmed(ctx, f.row.TenantID, cas(first, 1), receipt); !errors.Is(err, ErrSelectionConflict) {
		t.Fatal("wrong applied op", err)
	}
	simulateConfirmedFixture(t, f, first)
	active, err := f.store.CommitConfirmed(ctx, f.row.TenantID, cas(first, 1), receipt)
	if err != nil || active.State != SelectionActive || active.AppliedReceiptSHA256 != receipt {
		t.Fatalf("promote %v %+v", err, active)
	}
	s := mustSnapshot(t, f)
	if s.Revision != 2 || s.Active.ID != first.ID || s.Pending != nil {
		t.Fatal("wrong active pointers")
	}
	if again, err := f.store.CommitConfirmed(ctx, f.row.TenantID, cas(first, 1), receipt); err != nil || again.ID != active.ID || mustSnapshot(t, f).Revision != 2 {
		t.Fatal("promotion replay changed state", err)
	}
	if _, err = f.store.CommitConfirmed(ctx, f.row.TenantID, cas(first, 1), strings.Repeat("d", 64)); !errors.Is(err, ErrSelectionConflict) {
		t.Fatal("conflicting receipt accepted", err)
	}
	// Pending next version leaves first confirmed proof active.
	p := proofFixture()
	p.Version = "2.0.0"
	p.CatalogSHA256 = strings.Repeat("f", 64)
	cancel, err := f.store.Begin(ctx, f.row.TenantID, makeBegin(f, 2, 1, 2, p))
	if err != nil {
		t.Fatal(err)
	}
	s = mustSnapshot(t, f)
	if s.Active.ID != first.ID || s.Pending.ID != cancel.ID || s.InstallationGeneration != 1 {
		t.Fatal("pending superseded active")
	}
	out, err := f.store.CancelPending(ctx, f.row.TenantID, cas(cancel, 3))
	if err != nil || out.State != SelectionCancelled || mustSnapshot(t, f).Active.ID != first.ID || mustSnapshot(t, f).Revision != 4 {
		t.Fatal("cancel affected active", err)
	}
	if _, err = f.store.Begin(ctx, f.row.TenantID, makeBegin(f, 4, 1, 2, p)); !errors.Is(err, ErrSelectionConflict) {
		t.Fatal("consumed candidate generation reused", err)
	}
	next, err := f.store.Begin(ctx, f.row.TenantID, makeBegin(f, 4, 1, 3, p))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.store.CancelPending(ctx, f.row.TenantID, cas(cancel, 3)); err != nil || mustSnapshot(t, f).Pending.ID != next.ID {
		t.Fatal("cancel replay removed newer pending", err)
	}
	simulateConfirmedFixture(t, f, next)
	confirmed, err := f.store.CommitConfirmed(ctx, f.row.TenantID, cas(next, 5), strings.Repeat("c", 64))
	if err != nil || confirmed.State != SelectionActive {
		t.Fatal(err)
	}
	old, err := f.store.ReadOperation(ctx, f.row.TenantID, f.row.ID, first.OperationID)
	if err != nil || old.State != SelectionRetired || old.Proof != first.Proof || old.ProofSHA256 != first.ProofSHA256 {
		t.Fatal("historical signed proof lost")
	}
	// Reopen after promotion and verify both active pin and retired original.
	sqlDB, _ := f.db.DB()
	if err = sqlDB.Close(); err != nil {
		t.Fatal(err)
	}
	f.db = openSelectionTestDB(t, f.path)
	f.store = NewSelectionRepo(func() *gorm.DB { return f.db })
	s = mustSnapshot(t, f)
	if s.Active.ID != next.ID || s.Active.Proof != p || s.Active.AppliedReceiptSHA256 != strings.Repeat("c", 64) || s.Revision != 6 || s.Pending != nil || countRows(t, f.db, &selectionRecord{}) != 3 {
		t.Fatal("wrong committed pointers after restart")
	}
	old, err = f.store.ReadOperation(ctx, f.row.TenantID, f.row.ID, first.OperationID)
	if err != nil || old.State != SelectionRetired || old.Proof != first.Proof {
		t.Fatal("retired proof lost on restart")
	}
}

func TestDurableSelectionRejectsStoredProofCorruption(t *testing.T) {
	ctx := context.Background()
	f := newSelectionDB(t, 1)
	rec, err := f.store.Begin(ctx, f.row.TenantID, makeBegin(f, 0, 1, 2, proofFixture()))
	if err != nil {
		t.Fatal(err)
	}
	if err = f.db.Model(&selectionRecord{}).Where("id = ?", rec.ID).Update("proof_json", `{"version":"different"}`).Error; err != nil {
		t.Fatal(err)
	}
	if _, err = f.store.Read(ctx, f.row.TenantID, f.row.ID); !errors.Is(err, ErrSelectionIntegrity) {
		t.Fatalf("corrupt proof read %v", err)
	}
	if _, err = f.store.CancelPending(ctx, f.row.TenantID, cas(rec, 1)); !errors.Is(err, ErrSelectionIntegrity) {
		t.Fatalf("corrupt proof mutated %v", err)
	}
}

func TestDurableSelectionConcurrentCASOneWinner(t *testing.T) {
	ctx := context.Background()
	f := newSelectionDB(t, 1)
	var wg sync.WaitGroup
	out := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := f.store.Begin(ctx, f.row.TenantID, makeBegin(f, 0, 1, int64(i+2), proofFixture()))
			out <- err
		}(i)
	}
	wg.Wait()
	close(out)
	won := 0
	for err := range out {
		if err == nil {
			won++
		} else if !errors.Is(err, ErrSelectionConflict) {
			t.Fatal(err)
		}
	}
	if won != 1 || countRows(t, f.db, &selectionRecord{}) != 1 || countRows(t, f.db, &selectionHead{}) != 1 || mustSnapshot(t, f).Revision != 1 {
		t.Fatalf("CAS winners %d", won)
	}
}

func TestDurableSelectionNoAutomaticMigration(t *testing.T) {
	db := openSelectionTestDB(t, filepath.Join(t.TempDir(), "legacy-only.sqlite"))
	if err := db.AutoMigrate(&Installation{}); err != nil {
		t.Fatal(err)
	}
	row := Installation{ID: uuid.NewString(), PluginID: "sunspec", TenantID: "legacy", Generation: 1, State: StateEnabled, Desired: DesiredEnabled, CatalogVersion: "1.0.0", ConfigPublic: "{}", SecretKeys: "[]"}
	if err := db.Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	r := NewSelectionRepo(func() *gorm.DB { return db })
	if db.Migrator().HasTable(&selectionRecord{}) || db.Migrator().HasTable(&selectionHead{}) {
		t.Fatal("construction migrated production-style legacy table")
	}
	if _, err := r.Read(context.Background(), row.TenantID, row.ID); err == nil {
		t.Fatal("missing additive tables silently assumed")
	}
	if db.Migrator().HasTable(&selectionRecord{}) || db.Migrator().HasTable(&selectionHead{}) {
		t.Fatal("read automatically migrated DB")
	}
}

func TestDurableSelectionHeadCASRollbackNoOrphan(t *testing.T) {
	f := newSelectionDB(t, 1)
	// Fail at head pointer CAS after target record is inserted.
	forced := errors.New("fixture forced head CAS failure")
	if err := f.db.Callback().Update().Before("gorm:update").Register("test:fail_selection_head_cas", func(tx *gorm.DB) {
		if tx.Statement.Table == "plugin_install_selection_heads" {
			tx.AddError(forced)
		}
	}); err != nil {
		t.Fatal(err)
	}
	_, err := f.store.Begin(context.Background(), f.row.TenantID, makeBegin(f, 0, 1, 2, proofFixture()))
	if !errors.Is(err, forced) || countRows(t, f.db, &selectionHead{}) != 0 || countRows(t, f.db, &selectionRecord{}) != 0 {
		t.Fatalf("failed transaction left orphan: %v", err)
	}
	var current Installation
	if err = f.db.Take(&current, "id = ?", f.row.ID).Error; err != nil || current.Generation != 1 || current.State != StateEnabled {
		t.Fatal("failed head transaction mutated legacy")
	}
}

func TestDurableSelectionIndependentSQLiteHandlesAndUniqueConstraints(t *testing.T) {
	ctx := context.Background()
	f := newSelectionDB(t, 1)
	secondDB := openSelectionTestDB(t, f.path)
	stores := []*SelectionRepo{f.store, NewSelectionRepo(func() *gorm.DB { return secondDB })}
	inputs := []BeginSelection{makeBegin(f, 0, 1, 2, proofFixture()), makeBegin(f, 0, 1, 3, proofFixture())}
	var wg sync.WaitGroup
	results := make([]error, 2)
	start := make(chan struct{})
	for i := range stores {
		wg.Add(1)
		go func(i int) { defer wg.Done(); <-start; _, results[i] = stores[i].Begin(ctx, f.row.TenantID, inputs[i]) }(i)
	}
	close(start)
	wg.Wait()
	winner := -1
	for i, err := range results {
		if err == nil {
			if winner >= 0 {
				t.Fatal("two independent DB handles won CAS")
			}
			winner = i
		}
	}
	if winner < 0 {
		t.Fatalf("no winner: %v", results)
	}
	// A SQLite write-lock error is transient; retry the exact losing
	// operation after winner settles and require the revision CAS conflict.
	loser := 1 - winner
	if _, err := stores[loser].Begin(ctx, f.row.TenantID, inputs[loser]); !errors.Is(err, ErrSelectionConflict) {
		t.Fatalf("stale independent handle replay %v (initial %v)", err, results[loser])
	}
	if countRows(t, f.db, &selectionRecord{}) != 1 || countRows(t, f.db, &selectionHead{}) != 1 {
		t.Fatal("independent CAS orphan/duplicate")
	}
	var old selectionRecord
	if err := f.db.Take(&old).Error; err != nil {
		t.Fatal(err)
	}
	duplicate := old
	duplicate.ID = uuid.NewString()
	duplicate.Generation++
	if err := f.db.Create(&duplicate).Error; err == nil {
		t.Fatal("composite operation uniqueness absent")
	}
	duplicate = old
	duplicate.ID = uuid.NewString()
	duplicate.OperationID = uuid.NewString()
	if err := f.db.Create(&duplicate).Error; err == nil {
		t.Fatal("composite generation uniqueness absent")
	}
	if countRows(t, f.db, &selectionRecord{}) != 1 {
		t.Fatal("duplicate proof record inserted")
	}
}
