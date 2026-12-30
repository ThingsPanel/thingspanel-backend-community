package plugininstall

// Characterization only: actual existing CE Engine and SQLite, synthetic
// Agent/identity/services. This intentionally demonstrates the unresolved
// collision, NOT a passing admission fence. No production candidate code.
import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

func firstAdmissionBoundaryFixture(t *testing.T, state string) (*env, *Installation, *DurableSelection) {
	t.Helper()
	v := newEnv(t)
	if err := v.db.AutoMigrate(&selectionHead{}, &selectionRecord{}); err != nil {
		t.Fatal(err)
	}
	p := proofFixture()
	p.PluginID = "homeassistant"
	p.ServiceIdentifier = "homeassistant"
	row := &Installation{ID: uuid.NewString(), TenantID: PlatformTenantID, PluginID: p.PluginID, State: state, Desired: DesiredEnabled, Generation: 0, CatalogVersion: p.Version, ConfigPublic: "{}", SecretKeys: "[]", OpID: uuid.NewString()}
	var rec *DurableSelection
	// Actual DB transaction using existing selection repo, including unique
	// installation row + immutable pending gen1. Test-only artificial admission;
	// no claimed Agent absence or successful reservation.
	err := v.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(row).Error; err != nil {
			return err
		}
		var e error
		rec, e = NewSelectionRepo(func() *gorm.DB { return tx }).beginUnadmitted(context.Background(), PlatformTenantID, BeginSelection{InstallationID: row.ID, OperationID: row.OpID, ExpectedRevision: 0, PriorGeneration: 0, Generation: 1, Proof: p})
		return e
	})
	if err != nil {
		t.Fatal(err)
	}
	return v, row, rec
}
func TestFirstAdmissionDormantStateStillLegacyWritableEvidence(t *testing.T) {
	ctx := context.Background()
	for _, action := range []string{"submit", "config", "uninstall", "save-guard-too-late"} {
		t.Run(action, func(t *testing.T) {
			v, row, rec := firstAdmissionBoundaryFixture(t, "selected_reserved")
			candidates, err := v.e.Repo.Candidates(v.e.now(), v.e.now().Add(-time.Minute))
			if err != nil || len(candidates) != 0 {
				t.Fatal("dormant fixture unexpectedly scheduled")
			}
			var got *Installation
			switch action {
			case "submit":
				got, err = v.e.Submit(ctx, PlatformTenantID, row.PluginID, "legacy-fixture", fullConfig())
			case "config":
				got, err = v.e.UpdateConfig(ctx, PlatformTenantID, row.ID, fullConfig())
			case "uninstall":
				got, err = v.e.Uninstall(ctx, PlatformTenantID, row.ID)
			case "save-guard-too-late":
				// Model a hypothetical persistence-only guard. The existing real Engine
				// already calls PutSecret before attempting the denied Save.
				fail := errors.New("fixture blocked installation save")
				if err = v.db.Callback().Update().Before("gorm:update").Register("fixture:deny-save", func(tx *gorm.DB) {
					if tx.Statement.Table == "plugin_installations" {
						tx.AddError(fail)
					}
				}); err != nil {
					t.Fatal(err)
				}
				got, err = v.e.Submit(ctx, PlatformTenantID, row.PluginID, "legacy-fixture", fullConfig())
				if !errors.Is(err, fail) || got != nil || v.agent.count("put_secret") != 1 {
					t.Fatal("expected observable pre-Save secret side effect", err)
				}
			}
			current, e := v.e.Repo.Get(PlatformTenantID, row.ID)
			if e != nil {
				t.Fatal(e)
			}
			pending, e := NewSelectionRepo(func() *gorm.DB { return v.db }).ReadOperation(ctx, PlatformTenantID, row.ID, rec.OperationID)
			if e != nil || pending.State != SelectionPending || pending.ID != rec.ID || pending.Generation != 1 {
				t.Fatal("pending fixture absent", e)
			}
			if action == "save-guard-too-late" {
				if current.OpID != row.OpID || current.State != "selected_reserved" {
					t.Fatal("blocked Save changed DB")
				}
			} else {
				if err != nil || got == nil || current.OpID == row.OpID {
					t.Fatal("expected legacy collision did not reproduce", err)
				}
				if action == "uninstall" {
					if current.State != StateUninstalling || v.agent.count("put_secret") != 0 {
						t.Fatal("unexpected uninstall characterization")
					}
				} else if current.State != StateInstalling || v.agent.count("put_secret") != 1 {
					t.Fatal("legacy action did not overwrite dormant intent")
				}
			}
			if len(v.ids.issued) != 0 || v.agent.prepares != 0 {
				t.Fatal("fixture unexpectedly executed install")
			}
			t.Log("OBSERVED legacy boundary collision on dormant selected reservation:", action)
		})
	}
}
func TestFirstAdmissionInstallingStateExposesLegacySchedulerEvidence(t *testing.T) {
	v, row, _ := firstAdmissionBoundaryFixture(t, StateInstalling)
	candidates, err := v.e.Repo.Candidates(v.e.now(), v.e.now().Add(-time.Minute))
	if err != nil || len(candidates) != 1 || candidates[0].ID != row.ID {
		t.Fatal("expected legacy scheduled selected fixture")
	}
	// Do NOT execute Reconcile. Actual selection of the row in Candidates proves
	// a scheduler route to legacy Prepare exists; source contract Reconcile
	// calls install on StateInstalling/DesiredEnabled.
	if len(v.ids.issued) != 0 || v.agent.prepares != 0 || v.agent.count("put_secret") != 0 {
		t.Fatal("no effects expected")
	}
	t.Log("OBSERVED installing selected reservation is eligible for legacy scheduler; execution deliberately not invoked")
}
