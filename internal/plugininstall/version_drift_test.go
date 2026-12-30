package plugininstall

import (
	"context"
	"errors"
	"testing"
	"time"
)

type versionDriftAgent struct {
	*fakeAgent
	version string
	extra   bool
}

func (a *versionDriftAgent) Catalog(ctx context.Context) ([]CatalogEntry, error) {
	rows, err := a.fakeAgent.Catalog(ctx)
	if err == nil {
		rows[0].Version = a.version
		if a.extra {
			rows[0].EnvUser["OWNER_REFERENCE"] = FieldSpec{Required: true, Secret: true}
		}
	}
	return rows, err
}

type versionHealth struct{ calls int }

func (h *versionHealth) Check(context.Context, CatalogEntry) error { h.calls++; return nil }

func driftEnv(t *testing.T) (*env, *versionDriftAgent, *versionHealth) {
	v := newEnv(t)
	a := &versionDriftAgent{fakeAgent: v.agent, version: "1.0.0"}
	h := &versionHealth{}
	v.e.Agent = a
	v.e.Health = h
	return v, a, h
}

func TestVersionDriftPreservesEnabledRowAndSecrets(t *testing.T) {
	v, a, h := driftEnv(t)
	ctx := context.Background()
	row, err := v.e.Submit(ctx, "tn1", "homeassistant", "initial", fullConfig())
	if err != nil {
		t.Fatal(err)
	}
	row = v.settle(t, "tn1", row.ID, StateEnabled)
	gen := row.Generation
	puts := a.count("put_secret")
	issued := len(v.ids.issued)
	prepared := a.prepares
	healthCalls := h.calls
	a.version = "2.0.0"
	a.extra = true
	for _, f := range []func() (*Installation, error){
		func() (*Installation, error) {
			return v.e.Submit(ctx, "tn1", "homeassistant", "new", map[string]string{"HA_BASE_URL": "http://another:8123", "HA_ACCESS_TOKEN": "would-overwrite"})
		},
		func() (*Installation, error) {
			return v.e.UpdateConfig(ctx, "tn1", row.ID, map[string]string{"HA_ACCESS_TOKEN": "would-overwrite", "OWNER_REFERENCE": "would-write"})
		},
	} {
		if _, err = f(); !errors.Is(err, ErrCatalogVersionChanged) {
			t.Fatalf("wrong error %v", err)
		}
	}
	got, _, err := v.e.Get("tn1", row.ID)
	if err != nil || got.State != StateEnabled || got.Generation != gen || got.CatalogVersion != "1.0.0" || got.ConfigPublic != row.ConfigPublic || got.SecretKeys != row.SecretKeys || a.count("put_secret") != puts || a.secrets["homeassistant/HA_ACCESS_TOKEN"] != secretValue {
		t.Fatalf("unexpected config/state/secret change: %+v %v", got, err)
	}
	// Idempotent no-op does not upgrade the healthy existing row.
	if same, err := v.e.Submit(ctx, "tn1", "homeassistant", "new-no-op", map[string]string{"HA_BASE_URL": "http://ha.local:8123"}); err != nil || same.CatalogVersion != "1.0.0" {
		t.Fatalf("no-op changed version %v %+v", err, same)
	}
	// Existing generation remains renewed even after many maintenance cycles;
	// no probe is made using another version's health contract.
	for i := 0; i < v.e.Timing.MaxMaintainAttempts+2; i++ {
		v.advance(6 * time.Minute)
		v.e.Tick(ctx)
	}
	got, _, err = v.e.Get("tn1", row.ID)
	if err != nil || got.State != StateEnabled || got.Generation != gen || got.CatalogVersion != "1.0.0" || got.Health != "degraded" || got.ErrorCode != CodeCatalogVersionChanged || h.calls != healthCalls || a.prepares != prepared || len(v.ids.issued) != issued || !v.ids.live || v.ids.revoked != 0 || v.ids.renewed != v.e.Timing.MaxMaintainAttempts+2 {
		t.Fatalf("maintenance changed live generation: %+v", got)
	}
	// Reappearance of matching version resumes normal health, no reinstall.
	a.version = "1.0.0"
	a.extra = false
	v.advance(6 * time.Minute)
	v.e.Tick(ctx)
	got, _, err = v.e.Get("tn1", row.ID)
	if err != nil || got.Health != "ok" || got.ErrorCode != "" || got.Generation != gen || h.calls != healthCalls+1 {
		t.Fatalf("same version not recovered %+v %v", got, err)
	}
}

func TestVersionDriftBetweenSubmitAndReconcileNoIdentity(t *testing.T) {
	v, a, _ := driftEnv(t)
	ctx := context.Background()
	row, err := v.e.Submit(ctx, "tn1", "homeassistant", "", fullConfig())
	if err != nil {
		t.Fatal(err)
	}
	a.version = "2.0.0"
	got := v.settle(t, "tn1", row.ID, StateFailed)
	if got.ErrorCode != CodeCatalogVersionChanged || got.CatalogVersion != "1.0.0" || got.Generation != 0 || len(v.ids.issued) != 0 || v.ids.revoked != 0 || a.prepares != 0 || a.count("secret_keys") != 0 {
		t.Fatalf("drift reached mutation %+v", got)
	}
	// Retry with matching current catalog works as before.
	a.version = "1.0.0"
	if _, err = v.e.Retry(ctx, "tn1", row.ID); err != nil {
		t.Fatal(err)
	}
	got = v.settle(t, "tn1", row.ID, StateEnabled)
	if got.Generation != 1 || got.CatalogVersion != "1.0.0" {
		t.Fatalf("%+v", got)
	}
}

func TestVersionDriftEnableRetryAndDisableUninstall(t *testing.T) {
	v, a, _ := driftEnv(t)
	ctx := context.Background()
	row, err := v.e.Submit(ctx, "tn1", "homeassistant", "", fullConfig())
	if err != nil {
		t.Fatal(err)
	}
	row = v.settle(t, "tn1", row.ID, StateEnabled)
	a.version = "2.0.0"
	// Stop is independent of today's catalog, still authorized.
	if _, err = v.e.Disable(ctx, "tn1", row.ID); err != nil {
		t.Fatal(err)
	}
	row = v.settle(t, "tn1", row.ID, StateInstalled)
	issued := len(v.ids.issued)
	prepared := a.prepares
	oldgen := row.Generation
	if _, err = v.e.Enable(ctx, "tn1", row.ID); err != nil {
		t.Fatal(err)
	}
	failed := v.settle(t, "tn1", row.ID, StateFailed)
	if failed.ErrorCode != CodeCatalogVersionChanged || failed.Generation != oldgen || len(v.ids.issued) != issued || a.prepares != prepared {
		t.Fatalf("implicit enable upgraded %+v", failed)
	}
	if _, err = v.e.Retry(ctx, "tn1", row.ID); err != nil {
		t.Fatal(err)
	}
	failed = v.settle(t, "tn1", row.ID, StateFailed)
	if failed.ErrorCode != CodeCatalogVersionChanged || failed.Generation != oldgen || len(v.ids.issued) != issued || a.prepares != prepared {
		t.Fatalf("implicit retry upgraded %+v", failed)
	}
	// Ordinary explicit uninstall/reinstall is still supported after prior
	// generation is stopped/revoked; not an automatic upgrade of a live row.
	if _, err = v.e.Uninstall(ctx, "tn1", row.ID); err != nil {
		t.Fatal(err)
	}
	v.settle(t, "tn1", row.ID, StateUninstalled)
	if _, err = v.e.Submit(ctx, "tn1", "homeassistant", "explicit-new-install", fullConfig()); err != nil {
		t.Fatal(err)
	}
	got := v.settle(t, "tn1", row.ID, StateEnabled)
	if got.CatalogVersion != "2.0.0" || got.Generation != oldgen+1 || !v.ids.live {
		t.Fatalf("explicit fresh installation failed %+v", got)
	}
}

func TestSameVersionIncompleteRunningConfigDoesNotWriteOrStopLease(t *testing.T) {
	v, a, _ := driftEnv(t)
	ctx := context.Background()
	row, err := v.e.Submit(ctx, "tn1", "homeassistant", "", fullConfig())
	if err != nil {
		t.Fatal(err)
	}
	row = v.settle(t, "tn1", row.ID, StateEnabled)
	puts := a.count("put_secret")
	// Even a wrongly republished same version requiring new fields cannot
	// send an existing running generation to pending_config with partial data.
	a.extra = true
	if _, err = v.e.UpdateConfig(ctx, "tn1", row.ID, map[string]string{"HA_ACCESS_TOKEN": "partial-change"}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("%v", err)
	}
	got, _, err := v.e.Get("tn1", row.ID)
	if err != nil || got.State != StateEnabled || got.Generation != row.Generation || a.count("put_secret") != puts || a.secrets["homeassistant/HA_ACCESS_TOKEN"] != secretValue {
		t.Fatalf("partial config affected live row %+v", got)
	}
	v.advance(6 * time.Minute)
	v.e.Tick(ctx)
	if !v.ids.live || v.ids.renewed != 1 || a.prepares != 1 {
		t.Fatal("old lease interrupted")
	}
}

func TestUnknownInstalledVersionDoesNotGuess(t *testing.T) {
	v, a, _ := driftEnv(t)
	ctx := context.Background()
	row, err := v.e.Submit(ctx, "tn1", "homeassistant", "", fullConfig())
	if err != nil {
		t.Fatal(err)
	}
	row = v.settle(t, "tn1", row.ID, StateEnabled)
	// Historical legacy row with no version label is intentionally not
	// auto-labelled from today's signed manifest. Continue renewal only.
	if err = v.db.Model(&Installation{}).Where("id = ?", row.ID).Update("catalog_version", "").Error; err != nil {
		t.Fatal(err)
	}
	puts := a.count("put_secret")
	if _, err = v.e.UpdateConfig(ctx, "tn1", row.ID, map[string]string{"HA_ACCESS_TOKEN": "replace"}); !errors.Is(err, ErrCatalogVersionChanged) {
		t.Fatalf("%v", err)
	}
	v.advance(6 * time.Minute)
	v.e.Tick(ctx)
	got, _, err := v.e.Get("tn1", row.ID)
	if err != nil || got.CatalogVersion != "" || got.State != StateEnabled || got.ErrorCode != CodeCatalogVersionChanged || got.Generation != row.Generation || a.count("put_secret") != puts || !v.ids.live || v.ids.renewed != 1 {
		t.Fatalf("legacy row changed %+v %v", got, err)
	}
}
