package plugininstall

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

func gateFixture(t *testing.T, db *gorm.DB) (Installation, *EffectGateStore, BeginSelection) {
	t.Helper()
	r := Installation{ID: uuid.NewString(), TenantID: "fixture-owner", PluginID: "sunspec-" + uuid.NewString()[:8], Generation: 4, CatalogVersion: "1.0.0", State: StateEnabled, Desired: DesiredEnabled, ConfigPublic: "{}", SecretKeys: "[]", OpID: uuid.NewString()}
	if err := db.Create(&r).Error; err != nil {
		t.Fatal(err)
	}
	p := proofFixture()
	p.PluginID = r.PluginID
	s := NewEffectGateStore(func() *gorm.DB { return db })
	in := BeginSelection{InstallationID: r.ID, OperationID: uuid.NewString(), PriorGeneration: 4, Generation: 5, Proof: p}
	return r, s, in
}
func stageGate(t *testing.T, s *EffectGateStore, r Installation) {
	t.Helper()
	if err := s.StageLegacyIdle(context.Background(), r.TenantID, r.ID, r.OpID, r.Generation); err != nil {
		t.Fatal(err)
	}
}
func gateRaceScenarios(t *testing.T, db *gorm.DB) {
	t.Helper()
	ctx := context.Background()
	for i := 0; i < 8; i++ {
		r, s, in := gateFixture(t, db)
		stageGate(t, s, r)
		var a, b error
		var c, d EffectClaim
		var rec *DurableSelection
		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			c, a = s.reserveLegacyUnbound(ctx, r.TenantID, r.ID, uuid.NewString(), r.Generation, 0)
		}()
		go func() { defer wg.Done(); <-start; d, rec, b = s.ReserveSelected(ctx, r.TenantID, in, 0) }()
		close(start)
		wg.Wait()
		if (a == nil) == (b == nil) {
			t.Fatalf("expected exactly one competing claim winner, got %v / %v", a, b)
		}
		g, err := s.Read(ctx, r.TenantID, r.ID)
		if err != nil {
			t.Fatal(err)
		}
		if a == nil {
			if g.Mode != effectLegacy || g.token() != c || g.State != effectReserved {
				t.Fatal("wrong legacy owner")
			}
			if _, _, err = s.ReserveSelected(ctx, r.TenantID, in, g.Epoch); err == nil {
				t.Fatal("selected admission crossed reserved legacy")
			}
			if err = s.markDispatchUnbound(ctx, r.TenantID, c); err != nil {
				t.Fatal(err)
			}
			if err = s.markDispatchUnbound(ctx, r.TenantID, c); err == nil {
				t.Fatal("duplicate dispatch allowed")
			}
			if err = s.markUncertainUnbound(ctx, r.TenantID, c); err != nil {
				t.Fatal(err)
			}
			if err = s.abortBeforeDispatchUnbound(ctx, r.TenantID, c); err == nil {
				t.Fatal("cleared uncertain ownership")
			}
			if _, _, err = s.ReserveSelected(ctx, r.TenantID, in, g.Epoch); err == nil {
				t.Fatal("selected crossed uncertain ownership")
			}
			var count int64
			if err = db.Model(&selectionHead{}).Where("installation_id = ?", r.ID).Count(&count).Error; err != nil || count != 0 {
				t.Fatal("losing selected created head", err)
			}
		} else {
			if g.Mode != effectSelected || g.token() != d || g.State != effectReserved || rec == nil {
				t.Fatal("wrong selected owner")
			}
			snap, err := NewSelectionRepo(func() *gorm.DB { return db }).Read(ctx, r.TenantID, r.ID)
			if err != nil || snap.Pending == nil || snap.Pending.ID != rec.ID {
				t.Fatal("selected proof not atomic", err)
			}
			if _, err = s.reserveLegacyUnbound(ctx, r.TenantID, r.ID, uuid.NewString(), r.Generation, g.Epoch); err == nil {
				t.Fatal("legacy crossed selected ownership")
			}
		}
	}
	t.Log("actual independent transaction races: exactly one owner per installation")
}
func gateDeterministicScenarios(t *testing.T, db *gorm.DB) {
	t.Helper()
	ctx := context.Background()
	r, s, in := gateFixture(t, db)
	if _, _, err := s.ReserveSelected(ctx, r.TenantID, in, 0); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatal("missing gate treated as positive", err)
	}
	if _, err := s.reserveLegacyUnbound(ctx, r.TenantID, r.ID, uuid.NewString(), 4, 0); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatal("missing gate legacy claim accepted", err)
	}
	stageGate(t, s, r)
	// An old lease (even expired) or old installing state is not proof of
	// durable idle. Old binaries must be drained before staged use.
	if err := db.Model(&Installation{}).Where("id = ?", r.ID).Update("lease_owner", "old-worker").Error; err != nil {
		t.Fatal(err)
	}
	if _, err := s.reserveLegacyUnbound(ctx, r.TenantID, r.ID, uuid.NewString(), 4, 0); err == nil {
		t.Fatal("legacy pre-existing lease accepted")
	}
	if _, _, err := s.ReserveSelected(ctx, r.TenantID, in, 0); err == nil {
		t.Fatal("selected pre-existing lease accepted")
	}
	if err := db.Model(&Installation{}).Where("id = ?", r.ID).Updates(map[string]any{"lease_owner": "", "state": StateInstalling}).Error; err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ReserveSelected(ctx, r.TenantID, in, 0); err == nil {
		t.Fatal("selected installing row accepted")
	}
	if err := db.Model(&Installation{}).Where("id = ?", r.ID).Update("state", StateEnabled).Error; err != nil {
		t.Fatal(err)
	}
	c, err := s.reserveLegacyUnbound(ctx, r.TenantID, r.ID, uuid.NewString(), 4, 0)
	if err != nil {
		t.Fatal(err)
	}
	wrong := c
	wrong.Claim = uuid.NewString()
	if err = s.markDispatchUnbound(ctx, r.TenantID, wrong); err == nil {
		t.Fatal("forged claim accepted")
	}
	if err = s.markDispatchUnbound(ctx, "foreign", c); err == nil {
		t.Fatal("foreign dispatch accepted")
	}
	if err = s.abortBeforeDispatchUnbound(ctx, r.TenantID, c); err != nil {
		t.Fatal(err)
	}
	if err = s.markDispatchUnbound(ctx, r.TenantID, c); err == nil {
		t.Fatal("stale dispatch accepted")
	}
	// A failed inner selection transaction must roll back the mode CAS.
	bad := in
	bad.Proof.PluginID = "foreign"
	if _, _, err = s.ReserveSelected(ctx, r.TenantID, bad, 1); err == nil {
		t.Fatal("bad selected proof accepted")
	}
	g, err := s.Read(ctx, r.TenantID, r.ID)
	if err != nil || g.Mode != effectLegacy || g.Epoch != 1 || g.State != effectIdle {
		t.Fatal("failed admission left mode changed", err)
	}
	token, rec, err := s.ReserveSelected(ctx, r.TenantID, in, 1)
	if err != nil || rec == nil {
		t.Fatal("selected reservation failed", err)
	}
	if err = s.abortBeforeDispatchUnbound(ctx, r.TenantID, token); err == nil {
		t.Fatal("selected mode reverted")
	}
	// No first selected admission based on missing history/empty fixture.
	first := Installation{ID: uuid.NewString(), TenantID: r.TenantID, PluginID: "first-fixture", State: StatePendingConfig, Desired: DesiredEnabled, ConfigPublic: "{}", SecretKeys: "[]"}
	if err = db.Create(&first).Error; err != nil {
		t.Fatal(err)
	}
	stageGate(t, s, first)
	proof := proofFixture()
	proof.PluginID = first.PluginID
	if _, _, err = s.ReserveSelected(ctx, first.TenantID, BeginSelection{InstallationID: first.ID, OperationID: uuid.NewString(), Generation: 1, Proof: proof}, 0); err == nil {
		t.Fatal("first selected inferred from empty history")
	}
}
func TestEffectGateSQLiteTransactions(t *testing.T) {
	f := newSelectionDB(t, 4)
	ddl := filepath.Join("testdata", "selection_dialects", "effect_gate.sql")
	selectionExecDDL(t, f.db, ddl)
	selectionExecDDL(t, f.db, ddl)
	gateDeterministicScenarios(t, f.db)
	gateRaceScenarios(t, f.db)
	// Force both uncertain and restart readback independent of race winner.
	ctx := context.Background()
	r, store, in := gateFixture(t, f.db)
	stageGate(t, store, r)
	c, err := store.reserveLegacyUnbound(ctx, r.TenantID, r.ID, uuid.NewString(), r.Generation, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.markDispatchUnbound(ctx, r.TenantID, c); err != nil {
		t.Fatal(err)
	}
	if err = store.markUncertainUnbound(ctx, r.TenantID, c); err != nil {
		t.Fatal(err)
	}
	db := openSelectionTestDB(t, f.path)
	restarted := NewEffectGateStore(func() *gorm.DB { return db })
	g, err := restarted.Read(ctx, r.TenantID, r.ID)
	if err != nil || g.State != effectUncertain || g.token() != c {
		t.Fatal("uncertain ownership not retained", err)
	}
	if err = restarted.markDispatchUnbound(ctx, r.TenantID, c); err == nil {
		t.Fatal("post-restart redispatch")
	}
	if err = restarted.abortBeforeDispatchUnbound(ctx, r.TenantID, c); err == nil {
		t.Fatal("post-restart uncertain cleared")
	}
	if _, _, err = restarted.ReserveSelected(ctx, r.TenantID, in, g.Epoch); err == nil {
		t.Fatal("post-restart selected crossed uncertain")
	}
	var rows []effectGateRow
	if err := db.Where("state IN ?", []string{effectReserved, effectUncertain}).Find(&rows).Error; err != nil || len(rows) != 10 {
		t.Fatal("durable gate ownership not persisted", err)
	}
}
func TestEffectGatePostgresTransactions(t *testing.T) {
	db := selectionPGOpen(t)
	var n int64
	if err := db.Raw("SELECT COUNT(*) FROM information_schema.tables WHERE table_schema='public'").Scan(&n).Error; err != nil || n != 0 {
		t.Fatal("fixture database not empty")
	}
	selectionExecDDL(t, db, filepath.Join("..", "..", "sql", "34.sql"))
	selectionExecDDL(t, db, filepath.Join("testdata", "selection_dialects", "postgres.sql"))
	ddl := filepath.Join("testdata", "selection_dialects", "effect_gate.sql")
	selectionExecDDL(t, db, ddl)
	selectionExecDDL(t, db, ddl)
	gateDeterministicScenarios(t, db)
	gateRaceScenarios(t, db)
}
