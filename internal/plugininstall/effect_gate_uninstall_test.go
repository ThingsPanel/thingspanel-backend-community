package plugininstall

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

func boundInput(t *testing.T, db *gorm.DB, r Installation) UninstallReservation {
	t.Helper()
	var actual Installation
	if err := db.Take(&actual, "id = ?", r.ID).Error; err != nil {
		t.Fatal(err)
	}
	return UninstallReservation{InstallationID: r.ID, PriorOperationID: actual.OpID, PriorGeneration: actual.Generation, PriorState: actual.State, PriorDesired: actual.Desired, PriorUpdatedAt: actual.UpdatedAt, ExpectedEpoch: 0, OperationID: uuid.NewString()}
}
func requireBoundRow(t *testing.T, db *gorm.DB, id string) Installation {
	t.Helper()
	var r Installation
	if err := db.Take(&r, "id = ?", id).Error; err != nil {
		t.Fatal(err)
	}
	return r
}
func changeBoundFixture(t *testing.T, db *gorm.DB, id string, fields map[string]any) {
	t.Helper()
	if err := db.Model(&Installation{}).Where("id = ?", id).Updates(fields).Error; err != nil {
		t.Fatal(err)
	}
}
func boundUninstallScenarios(t *testing.T, db *gorm.DB) {
	t.Helper()
	ctx := context.Background()
	r, s, selected := gateFixture(t, db)
	stageGate(t, s, r)
	in := boundInput(t, db, r)
	old := requireBoundRow(t, db, r.ID)
	for _, mut := range []func(*UninstallReservation){
		func(x *UninstallReservation) { x.PriorOperationID = uuid.NewString() },
		func(x *UninstallReservation) { x.PriorGeneration++ },
		func(x *UninstallReservation) { x.PriorState = StateInstalled },
		func(x *UninstallReservation) { x.PriorDesired = DesiredDisabled },
		func(x *UninstallReservation) { x.PriorUpdatedAt = x.PriorUpdatedAt.Add(-time.Second) },
		func(x *UninstallReservation) { x.ExpectedEpoch++ },
		func(x *UninstallReservation) { x.OperationID = x.PriorOperationID },
	} {
		bad := in
		mut(&bad)
		if _, err := s.ReserveBoundUninstall(ctx, r.TenantID, bad); err == nil {
			t.Fatal("stale/invalid prior accepted")
		}
	}
	if _, err := s.ReserveBoundUninstall(ctx, "foreign", in); err == nil {
		t.Fatal("foreign reserve accepted")
	}
	// A prior lease owner or timestamp denies even with otherwise fresh input.
	for _, fields := range []map[string]any{{"lease_owner": "old-worker"}, {"lease_until": time.Now().UTC().Add(-time.Hour)}} {
		changeBoundFixture(t, db, r.ID, fields)
		fresh := boundInput(t, db, r)
		if _, err := s.ReserveBoundUninstall(ctx, r.TenantID, fresh); err == nil {
			t.Fatal("existing prior lease accepted")
		}
		changeBoundFixture(t, db, r.ID, map[string]any{"lease_owner": "", "lease_until": nil})
	}
	in = boundInput(t, db, r)
	old = requireBoundRow(t, db, r.ID)
	// A nested update failure after gate CAS must roll back both.
	injected := errors.New("fixture blocked installation update")
	const hook = "fixture:deny-bound-installation-update"
	if err := db.Callback().Update().Before("gorm:update").Register(hook, func(tx *gorm.DB) {
		if tx.Statement.Table == "plugin_installations" {
			tx.AddError(injected)
		}
	}); err != nil {
		t.Fatal(err)
	}
	_, err := s.ReserveBoundUninstall(ctx, r.TenantID, in)
	if !errors.Is(err, injected) {
		t.Fatal("reservation rollback did not hit installation CAS", err)
	}
	if err = db.Callback().Update().Remove(hook); err != nil {
		t.Fatal(err)
	}
	g, err := s.Read(ctx, r.TenantID, r.ID)
	if err != nil || g.State != effectIdle || g.Epoch != 0 || !reflect.DeepEqual(old, requireBoundRow(t, db, r.ID)) {
		t.Fatal("reservation rollback changed row/gate", err)
	}
	// Two exact prior contenders: one authoritative new operation only.
	other := in
	other.OperationID = uuid.NewString()
	start := make(chan struct{})
	var wg sync.WaitGroup
	var a, b error
	var c, d EffectClaim
	wg.Add(2)
	go func() { defer wg.Done(); <-start; c, a = s.ReserveBoundUninstall(ctx, r.TenantID, in) }()
	go func() { defer wg.Done(); <-start; d, b = s.ReserveBoundUninstall(ctx, r.TenantID, other) }()
	close(start)
	wg.Wait()
	if (a == nil) == (b == nil) {
		t.Fatal("expected single bound owner", a, b)
	}
	if a != nil {
		c = d
	}
	row := requireBoundRow(t, db, r.ID)
	if !matchesBoundUninstall(row, c, boundUninstallReserved) || row.ConfigPublic != old.ConfigPublic || row.SecretKeys != old.SecretKeys || row.CatalogVersion != old.CatalogVersion || row.IdempotencyKey != old.IdempotencyKey {
		t.Fatal("bound request changed non-operation fields")
	}
	if _, err = s.ReserveBoundUninstall(ctx, r.TenantID, in); err == nil {
		t.Fatal("stale input accepted")
	}
	if _, _, err = s.ReserveSelected(ctx, r.TenantID, selected, c.Epoch); err == nil {
		t.Fatal("selected crossed bound operation")
	}
	if err = s.abortBeforeDispatchUnbound(ctx, r.TenantID, c); err == nil {
		t.Fatal("bound request aborted by raw primitive")
	}
	if err = s.markDispatchUnbound(ctx, r.TenantID, c); err == nil {
		t.Fatal("bound dispatch bypass")
	}
	forged := c
	forged.Claim = uuid.NewString()
	if err = s.CheckBoundUninstallDispatch(ctx, r.TenantID, forged); err == nil {
		t.Fatal("forged dispatch accepted")
	}
	if err = s.CheckBoundUninstallDispatch(ctx, "foreign", c); err == nil {
		t.Fatal("foreign dispatch accepted")
	}
	// Explicit fixture-only tampering: each authoritative mismatch must deny
	// without changing gate or operation step. Restore exact value before next.
	for _, x := range []struct{ bad, restore map[string]any }{
		{map[string]any{"op_id": uuid.NewString()}, map[string]any{"op_id": c.OperationID}},
		{map[string]any{"state": StateEnabled}, map[string]any{"state": StateUninstalling}},
		{map[string]any{"desired": DesiredEnabled}, map[string]any{"desired": DesiredAbsent}},
		{map[string]any{"generation": c.Generation + 1}, map[string]any{"generation": c.Generation}},
		{map[string]any{"lease_owner": "old-worker"}, map[string]any{"lease_owner": c.Claim}},
		{map[string]any{"lease_until": time.Now().UTC().Add(time.Hour)}, map[string]any{"lease_until": nil}},
		{map[string]any{"op_step": "old-step"}, map[string]any{"op_step": boundUninstallReserved}},
	} {
		changeBoundFixture(t, db, r.ID, x.bad)
		if err = s.CheckBoundUninstallDispatch(ctx, r.TenantID, c); err == nil {
			t.Fatal("authoritative mismatch accepted")
		}
		g, err = s.Read(ctx, r.TenantID, r.ID)
		if err != nil || g.State != effectReserved || g.token() != c {
			t.Fatal("denial changed gate", err)
		}
		changeBoundFixture(t, db, r.ID, x.restore)
	}
	// An old binary sees nil lease_until as available despite new owner.
	// This test demonstrates why old workers MUST be excluded before enabling.
	repo := NewRepo(func() *gorm.DB { return db })
	claimed, err := repo.Claim(r.ID, "old-worker", time.Now().UTC(), time.Now().UTC().Add(time.Hour))
	if err != nil || !claimed {
		t.Fatal("expected historical old Claim collision", err)
	}
	if err = s.CheckBoundUninstallDispatch(ctx, r.TenantID, c); err == nil {
		t.Fatal("old claim overwrite accepted")
	}
	changeBoundFixture(t, db, r.ID, map[string]any{"lease_owner": c.Claim, "lease_until": nil})
	if err = db.Callback().Update().Before("gorm:update").Register(hook, func(tx *gorm.DB) {
		if tx.Statement.Table == "plugin_installations" {
			tx.AddError(injected)
		}
	}); err != nil {
		t.Fatal(err)
	}
	err = s.CheckBoundUninstallDispatch(ctx, r.TenantID, c)
	if !errors.Is(err, injected) {
		t.Fatal("dispatch rollback did not hit row CAS", err)
	}
	if err = db.Callback().Update().Remove(hook); err != nil {
		t.Fatal(err)
	}
	g, err = s.Read(ctx, r.TenantID, r.ID)
	if err != nil || g.State != effectReserved || !matchesBoundUninstall(requireBoundRow(t, db, r.ID), c, boundUninstallReserved) {
		t.Fatal("dispatch rollback lost reservation", err)
	}
	if err = s.CheckBoundUninstallDispatch(ctx, r.TenantID, c); err != nil {
		t.Fatal(err)
	}
	g, err = s.Read(ctx, r.TenantID, r.ID)
	if err != nil || g.State != effectInFlight || !matchesBoundUninstall(requireBoundRow(t, db, r.ID), c, boundUninstallInflight) {
		t.Fatal("bound preflight did not persist atomic state", err)
	}
	if err = s.CheckBoundUninstallDispatch(ctx, r.TenantID, c); err == nil {
		t.Fatal("redispatch accepted")
	}
	if err = s.abortBeforeDispatchUnbound(ctx, r.TenantID, c); err == nil {
		t.Fatal("inflight bound abort accepted")
	}
	if _, _, err = s.ReserveSelected(ctx, r.TenantID, selected, c.Epoch); err == nil {
		t.Fatal("selected crossed inflight bound")
	}
	// Stable installed/disabled row follows the same checked transition.
	r2, s2, _ := gateFixture(t, db)
	changeBoundFixture(t, db, r2.ID, map[string]any{"state": StateInstalled, "desired": DesiredDisabled})
	stageGate(t, s2, r2)
	c2, err := s2.ReserveBoundUninstall(ctx, r2.TenantID, boundInput(t, db, r2))
	if err != nil || !matchesBoundUninstall(requireBoundRow(t, db, r2.ID), c2, boundUninstallReserved) {
		t.Fatal("installed disabled reservation failed", err)
	}
	t.Log("PASS exact bound Uninstall operation CAS, nested rollback, prior/foreign/replay and authoritative mismatch denial; old Claim collision proves rollout prerequisite")
}
func TestBoundUninstallSQLiteTransactions(t *testing.T) {
	f := newSelectionDB(t, 4)
	selectionExecDDL(t, f.db, filepath.Join("testdata", "selection_dialects", "effect_gate.sql"))
	boundUninstallScenarios(t, f.db)
	db := openSelectionTestDB(t, f.path)
	requireBoundUninstallRestart(t, db)
}
func requireBoundUninstallRestart(t *testing.T, db *gorm.DB) {
	t.Helper()
	ctx := context.Background()
	var gates []effectGateRow
	if err := db.Where("state = ?", effectInFlight).Find(&gates).Error; err != nil || len(gates) != 1 {
		t.Fatal("inflight bound durable row absent", err)
	}
	g := gates[0]
	r := requireBoundRow(t, db, g.InstallationID)
	s := NewEffectGateStore(func() *gorm.DB { return db })
	if !matchesBoundUninstall(r, g.token(), boundUninstallInflight) {
		t.Fatal("authoritative bound state not retained")
	}
	if err := s.CheckBoundUninstallDispatch(ctx, r.TenantID, g.token()); err == nil {
		t.Fatal("reopened dispatch accepted")
	}
	if err := s.abortBeforeDispatchUnbound(ctx, r.TenantID, g.token()); err == nil {
		t.Fatal("reopened abort accepted")
	}
	t.Log("PASS reopened bound operation remains non-expiring; redispatch and abort denied")
}
