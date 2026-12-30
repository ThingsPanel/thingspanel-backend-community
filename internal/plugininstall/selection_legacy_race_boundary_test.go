package plugininstall

// Negative characterization only, actual SQLite + existing Repo/Engine,
// synthetic Agent calls only. No executable positive selected admission.
import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

func legacySelectionRaceFixture(t *testing.T) (*env, *Installation, *SelectionRepo, BeginSelection) {
	t.Helper()
	v := newEnv(t)
	if err := v.db.AutoMigrate(&selectionHead{}, &selectionRecord{}); err != nil {
		t.Fatal(err)
	}
	p := proofFixture()
	p.PluginID = "homeassistant"
	p.ServiceIdentifier = "homeassistant"
	// Real legacy row without a selection head. No prior Agent effects.
	row := &Installation{ID: uuid.NewString(), TenantID: PlatformTenantID, PluginID: p.PluginID, State: StatePendingConfig, Desired: DesiredEnabled, Generation: 0, ConfigPublic: "{}", SecretKeys: "[]"}
	if err := v.e.Repo.Create(row); err != nil {
		t.Fatal(err)
	}
	sr := NewSelectionRepo(func() *gorm.DB { return v.db })
	in := BeginSelection{InstallationID: row.ID, OperationID: uuid.NewString(), ExpectedRevision: 0, PriorGeneration: 0, Generation: 1, Proof: p}
	return v, row, sr, in
}

func TestNonAtomicNoHeadCheckCanPrecedeSelectedBeginEvidence(t *testing.T) {
	ctx := context.Background()
	v, row, sr, in := legacySelectionRaceFixture(t)
	stale, err := v.e.Repo.Get(PlatformTenantID, row.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Model the proposed uncoordinated guard: successful read then released DB
	// transaction. The actual existing APIs permit the subsequent interleaving.
	snap, err := sr.Read(ctx, PlatformTenantID, row.ID)
	if err != nil || snap.Revision != 0 || snap.Active != nil || snap.Pending != nil {
		t.Fatal("expected authorized legacy-old snapshot", err)
	}
	entry, err := v.e.entry(ctx, row.PluginID)
	if err != nil {
		t.Fatal(err)
	}
	public, secret, err := splitValues(entry, fullConfig())
	if err != nil {
		t.Fatal(err)
	}
	// The selected writer can take the row lock and commit before old effect.
	rec, err := sr.beginUnadmitted(ctx, PlatformTenantID, in)
	if err != nil {
		t.Fatal(err)
	}
	// Existing apply on old row now writes a synthetic secret after ownership
	// changed. A pre-check outside common transaction/intent is not protection.
	got, err := v.e.apply(ctx, stale, entry, public, secret, "legacy-stale")
	if err != nil || got == nil || v.agent.count("put_secret") != 1 {
		t.Fatal("expected pre-secret race witness", err)
	}
	actual, err := sr.ReadOperation(ctx, PlatformTenantID, row.ID, in.OperationID)
	if err != nil || actual.ID != rec.ID || actual.State != SelectionPending {
		t.Fatal("selected proof not retained", err)
	}
	current, err := v.e.Repo.Get(PlatformTenantID, row.ID)
	if err != nil || current.State != StateInstalling || current.OpID == in.OperationID {
		t.Fatal("expected old mutation after selected Begin", err)
	}
	if v.agent.prepares != 0 || len(v.ids.issued) != 0 {
		t.Fatal("unexpected external effect")
	}
	t.Log("OBSERVED no-head read can go stale before existing apply synthetic PutSecret")
}

func TestLegacyClaimDoesNotFenceSelectedBeginEvidence(t *testing.T) {
	ctx := context.Background()
	v, row, sr, in := legacySelectionRaceFixture(t)
	now := v.e.now()
	ok, err := v.e.Repo.Claim(row.ID, "legacy-holder", now, now.Add(time.Hour))
	if err != nil || !ok {
		t.Fatal("legacy claim failed", err)
	}
	// A selected Begin takes a short transaction lock, but does not examine
	// the already-committed legacy reconcile lease or effect ownership.
	rec, err := sr.beginUnadmitted(ctx, PlatformTenantID, in)
	if err != nil || rec.State != SelectionPending {
		t.Fatal("expected conflicting selected begin accepted", err)
	}
	current, err := v.e.Repo.Get(PlatformTenantID, row.ID)
	if err != nil || current.LeaseOwner != "legacy-holder" || current.LeaseUntil == nil || !current.LeaseUntil.After(now) {
		t.Fatal("legacy holder vanished", err)
	}
	// Release then show that even on an owned/pending row a direct legacy
	// claim is allowed; no Reconcile is invoked, so no secret/identity/prepare.
	if err = v.e.Repo.Release(row.ID, "legacy-holder", nil); err != nil {
		t.Fatal(err)
	}
	ok, err = v.e.Repo.Claim(row.ID, "second-legacy", now, now.Add(time.Hour))
	if err != nil || !ok {
		t.Fatal("expected direct claim despite selected ownership", err)
	}
	if v.agent.prepares != 0 || v.agent.count("put_secret") != 0 || len(v.ids.issued) != 0 {
		t.Fatal("unexpected external effect")
	}
	t.Log("OBSERVED selected Begin and actual legacy Claim ignore each other's ownership")
}
