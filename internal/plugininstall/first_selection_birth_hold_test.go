package plugininstall

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"project/internal/model"
	"project/internal/pluginidentity"
)

type syntheticFirstBirthAuthority struct {
	value verifiedFirstBirthContext
	err   error
}

func (a syntheticFirstBirthAuthority) ResolveVerifiedFirstBirth(context.Context, *gorm.DB, firstBirthIntent) (verifiedFirstBirthContext, error) {
	return a.value, a.err
}

type firstBirthFixture struct {
	f      *selectionDBFixture
	intent firstBirthIntent
	auth   syntheticFirstBirthAuthority
}

func newFirstBirthFixture(t *testing.T) firstBirthFixture {
	t.Helper()
	f := newSelectionDB(t, 4)
	// Existing unrelated actual-shaped row retained, not selected.
	if err := f.db.AutoMigrate(&pluginidentity.Record{}, &model.ServicePlugin{}, &effectGateRow{}); err != nil {
		t.Fatal(err)
	}
	ddl := filepath.Join("testdata", "selection_dialects", "first_birth.sql")
	selectionExecDDL(t, f.db, ddl)
	selectionExecDDL(t, f.db, ddl)
	if err := f.db.Exec("CREATE TABLE users (id varchar(36) PRIMARY KEY,status varchar(1),auth_version bigint NOT NULL,authority varchar(50),tenant_id varchar(36))").Error; err != nil {
		t.Fatal(err)
	}
	if err := f.db.Exec("INSERT INTO users VALUES (?,?,?,?,?)", "fixture-first-actor", "N", 7, "SYS_ADMIN", "fixture-account-tenant").Error; err != nil {
		t.Fatal(err)
	}
	p := proofFixture()
	p.PluginID = "sunspec-first"
	p.ServiceIdentifier = "SUNSPEC-FIRST"
	i := firstBirthIntent{PlatformTenantID, "fixture-host", "fixture-host-epoch", uuid.NewString(), "fixture-request", p}
	a := syntheticFirstBirthAuthority{value: verifiedFirstBirthContext{i, "fixture-first-actor", "fixture-account-tenant", 7, "SYS_ADMIN", false, time.Now().Add(time.Hour), "synthetic-registration-reference", "synthetic-allocation-" + uuid.NewString()}}
	return firstBirthFixture{f, i, a}
}
func (x firstBirthFixture) changed(i firstBirthIntent) syntheticFirstBirthAuthority {
	a := x.auth
	a.value.Intent = i
	a.value.AllocationReference = "synthetic-allocation-" + uuid.NewString()
	return a
}
func TestFirstBirthAtomicSameAndLogicalServiceCompetition(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []string{"same-plugin", "same-logical-service"} {
		t.Run(kind, func(t *testing.T) {
			x := newFirstBirthFixture(t)
			other := x.intent
			other.OperationID = uuid.NewString()
			other.RequestKey = "fixture-request-2"
			if kind == "same-logical-service" {
				other.Selection.PluginID = "other-plugin"
				other.Selection.ServiceIdentifier = strings.ToLower(other.Selection.ServiceIdentifier)
			}
			a2 := x.changed(other)
			// Two independent requests and real transactions; loser never owns winner.
			var b1, b2 firstBirthRecord
			var e1, e2 error
			start := make(chan struct{})
			var wg sync.WaitGroup
			wg.Add(2)
			go func() { defer wg.Done(); <-start; b1, e1 = x.f.store.stageFirstBirth(ctx, x.auth, x.intent) }()
			go func() { defer wg.Done(); <-start; b2, e2 = x.f.store.stageFirstBirth(ctx, a2, other) }()
			close(start)
			wg.Wait()
			if (e1 == nil) == (e2 == nil) {
				t.Fatal("expected exactly one birth winner", e1, e2)
			}
			b := b1
			if e1 != nil {
				b = b2
			}
			if countRows(t, x.f.db, &firstBirthRow{}) != 1 || countRows(t, x.f.db, &Installation{}) != 2 || countRows(t, x.f.db, &selectionRecord{}) != 1 || countRows(t, x.f.db, &effectGateRow{}) != 1 {
				t.Fatal("losing birth left partial allocation")
			}
			// Actual new UUID unlike pre-existing row. No real identity, service or effect.
			if b.InstallationID == x.f.row.ID || !canonicalUUID(b.InstallationID) || countRows(t, x.f.db, &pluginidentity.Record{}) != 0 || countRows(t, x.f.db, &model.ServicePlugin{}) != 0 {
				t.Fatal("unexpected identity allocation or service effect")
			}
			r, err := NewRepo(func() *gorm.DB { return x.f.db }).Get(PlatformTenantID, b.InstallationID)
			if err != nil || r.State != stateSelectedBirth || r.Generation != 0 || r.OpID != b.Context.Intent.OperationID || r.ConfigPublic != "{}" || r.SecretKeys != "[]" {
				t.Fatal("not dormant CE birth", err)
			}
			snap, err := x.f.store.Read(ctx, PlatformTenantID, b.InstallationID)
			if err != nil || snap.Pending == nil || snap.Pending.ID != b.SelectionID || snap.Pending.Generation != 1 || snap.Pending.PriorGeneration != 0 {
				t.Fatal("pending proof not atomic", err)
			}
			if got, err := NewRepo(func() *gorm.DB { return x.f.db }).Get(x.f.row.TenantID, x.f.row.ID); err != nil || got.State != x.f.row.State || got.Generation != x.f.row.Generation || got.ConfigPublic != x.f.row.ConfigPublic {
				t.Fatal("old legacy row changed")
			}
			t.Log("PASS one immutable CE birth, selected gate and pending gen1 atomically; no runtime or service allocation")
		})
	}
}
func TestFirstBirthAuthorityConflictRollbackAndTombstone(t *testing.T) {
	ctx := context.Background()
	x := newFirstBirthFixture(t)
	if _, err := x.f.store.stageFirstBirth(ctx, nil, x.intent); err == nil {
		t.Fatal("missing authority accepted")
	}
	if _, err := x.f.store.stageFirstBirth(ctx, syntheticFirstBirthAuthority{err: errors.New("unknown lineage")}, x.intent); err == nil {
		t.Fatal("unknown lineage accepted")
	}
	for _, mut := range []func(*verifiedFirstBirthContext){
		func(v *verifiedFirstBirthContext) { v.Intent.HostEpoch = "foreign-epoch" },
		func(v *verifiedFirstBirthContext) { v.Intent.HostID = "foreign-host" },
		func(v *verifiedFirstBirthContext) { v.Intent.Selection.Version = "wrong" },
		func(v *verifiedFirstBirthContext) { v.ActorTenant = "foreign" },
		func(v *verifiedFirstBirthContext) { v.AuthVersion++ },
		func(v *verifiedFirstBirthContext) { v.Delegated = true },
		func(v *verifiedFirstBirthContext) { v.AllocationReference = "" },
		func(v *verifiedFirstBirthContext) { v.RegistrationReference = "" },
	} {
		a := x.auth
		mut(&a.value)
		if _, err := x.f.store.stageFirstBirth(ctx, a, x.intent); err == nil {
			t.Fatal("bad authority accepted")
		}
	}
	// Existing authoritative history even revoked blocks; no infer from deleted/
	// absent identity, and no mutation of real registry rows.
	now := time.Now().UTC()
	history := pluginidentity.Record{InstanceID: "pri_0123456789abcdef", PluginInstance: x.intent.Selection.PluginID, ServiceIdentifier: x.intent.Selection.ServiceIdentifier, TenantID: PlatformTenantID, Generation: 1, SecretSHA256: strings.Repeat("f", 64), CreatedAt: now.Add(-time.Hour), ExpiresAt: now, RevokedAt: &now}
	if err := x.f.db.Create(&history).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := x.f.store.stageFirstBirth(ctx, x.auth, x.intent); err == nil {
		t.Fatal("revoked identity history accepted")
	}
	alias := newFirstBirthFixture(t)
	history.InstanceID = "pri_abcdef0123456789"
	history.TenantID = "foreign"
	history.PluginInstance = "different-instance"
	history.ServiceIdentifier = strings.ToLower(alias.intent.Selection.ServiceIdentifier)
	if err := alias.f.db.Create(&history).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := alias.f.store.stageFirstBirth(ctx, alias.auth, alias.intent); err == nil {
		t.Fatal("foreign global logical service identity history accepted")
	}

	// Separate fixture removes artificial history only to exercise other cases.
	y := newFirstBirthFixture(t)
	svc := model.ServicePlugin{ID: uuid.NewString(), Name: "fixture existing service", ServiceIdentifier: strings.ToLower(y.intent.Selection.ServiceIdentifier), ServiceType: 2, CreateAt: now, UpdateAt: now}
	if err := y.f.db.Create(&svc).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := y.f.store.stageFirstBirth(ctx, y.auth, y.intent); err == nil {
		t.Fatal("existing global service accepted")
	}
	z := newFirstBirthFixture(t)
	existing := Installation{ID: uuid.NewString(), TenantID: PlatformTenantID, PluginID: z.intent.Selection.PluginID, State: StateUninstalled, Desired: DesiredAbsent, Generation: 1, CatalogVersion: "1.0.0", ConfigPublic: "{}", SecretKeys: "[]"}
	if err := z.f.db.Create(&existing).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := z.f.store.stageFirstBirth(ctx, z.auth, z.intent); err == nil {
		t.Fatal("old tombstoned installation accepted")
	}
	q := newFirstBirthFixture(t)
	const hook = "fixture:deny-birth-insert"
	injected := errors.New("synthetic birth insert failure")
	if err := q.f.db.Callback().Create().Before("gorm:create").Register(hook, func(tx *gorm.DB) {
		if tx.Statement.Table == "plugin_install_first_births" {
			tx.AddError(injected)
		}
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := q.f.store.stageFirstBirth(ctx, q.auth, q.intent); !errors.Is(err, injected) {
		t.Fatal("expected birth insert rollback", err)
	}
	if countRows(t, q.f.db, &Installation{}) != 1 || countRows(t, q.f.db, &selectionRecord{}) != 0 || countRows(t, q.f.db, &effectGateRow{}) != 0 || countRows(t, q.f.db, &firstBirthRow{}) != 0 {
		t.Fatal("failed birth leaked row/proof/gate")
	}
	if err := q.f.db.Callback().Create().Remove(hook); err != nil {
		t.Fatal(err)
	}
	// Actual actor check re-run after insert; synthetic in-transaction change
	// must roll back all newly allocated records and account mutation.
	const drift = "fixture:birth-auth-drift-after"
	mutated := false
	if err := q.f.db.Callback().Create().After("gorm:create").Before("gorm:commit_or_rollback_transaction").Register(drift, func(tx *gorm.DB) {
		if tx.Statement.Table == "plugin_install_first_births" {
			changed := tx.Session(&gorm.Session{NewDB: true}).Exec("UPDATE users SET auth_version=8 WHERE id=?", q.auth.value.ActorID)
			if changed.Error != nil || changed.RowsAffected != 1 {
				tx.AddError(errors.New("fixture post-insert update failed"))
				return
			}
			mutated = true
		}
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := q.f.store.stageFirstBirth(ctx, q.auth, q.intent); err == nil {
		t.Fatal("changed actor accepted")
	}
	if !mutated {
		t.Fatal("fixture post-insert authority drift did not actually run")
	}
	if countRows(t, q.f.db, &Installation{}) != 1 || countRows(t, q.f.db, &selectionRecord{}) != 0 || countRows(t, q.f.db, &effectGateRow{}) != 0 || countRows(t, q.f.db, &firstBirthRow{}) != 0 {
		t.Fatal("actor drift leaked allocation")
	}
	if err := q.f.db.Callback().Create().Remove(drift); err != nil {
		t.Fatal(err)
	}
	b, err := q.f.store.stageFirstBirth(ctx, q.auth, q.intent)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = q.f.store.stageFirstBirth(ctx, q.auth, q.intent); err == nil {
		t.Fatal("duplicate birth treated as new")
	}
	if err = q.f.store.tombstoneFirstBirth(ctx, nil, q.intent, b.InstallationID); err == nil {
		t.Fatal("unauthorized tombstone")
	}
	wrongCancel := q.auth
	wrongCancel.value.AllocationReference = "different-allocation"
	if err = q.f.store.tombstoneFirstBirth(ctx, wrongCancel, q.intent, b.InstallationID); err == nil {
		t.Fatal("wrong birth lineage tombstone accepted")
	}
	if err = q.f.store.tombstoneFirstBirth(ctx, q.auth, q.intent, b.InstallationID); err != nil {
		t.Fatal(err)
	}
	r, err := NewRepo(func() *gorm.DB { return q.f.db }).Get(PlatformTenantID, b.InstallationID)
	if err != nil || r.State != stateSelectedBirthTombstone || r.Generation != 0 {
		t.Fatal("tombstone installation not retained", err)
	}
	selection, err := q.f.store.ReadOperation(ctx, PlatformTenantID, b.InstallationID, q.intent.OperationID)
	if err != nil || selection.State != SelectionCancelled || selection.ID != b.SelectionID {
		t.Fatal("pending history not retained", err)
	}
	g, err := NewEffectGateStore(func() *gorm.DB { return q.f.db }).Read(ctx, PlatformTenantID, b.InstallationID)
	if err != nil || g.Mode != effectSelected || g.Claim != b.GateClaim || g.Generation != 1 {
		t.Fatal("tombstone released gate", err)
	}

	reopenedDB := openSelectionTestDB(t, q.f.path)
	reopened := NewSelectionRepo(func() *gorm.DB { return reopenedDB })
	got, state, err := reopened.readFirstBirth(ctx, q.intent.Tenant, b.InstallationID, q.intent.OperationID)
	if err != nil || state != birthTombstoned || got.InstallationID != b.InstallationID || got.ProofSHA256 != b.ProofSHA256 || got.GateClaim != b.GateClaim {
		t.Fatal("retained immutable birth lost", err)
	}
	again := q.intent
	again.OperationID = uuid.NewString()
	again.RequestKey = "new-request"
	if _, err = reopened.stageFirstBirth(ctx, q.changed(again), again); err == nil {
		t.Fatal("reopened tombstone reused")
	}
	t.Log("PASS authoritative context rejection, existing registry/history/tombstone conflicts, transactional rollback and retained reopened CE birth tombstone")
}
