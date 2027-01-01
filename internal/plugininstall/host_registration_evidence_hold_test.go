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
)

// Explicit synthetic verification only; no real user token, daemon evidence,
// Agent credential or independently authenticated host registration.
type syntheticHostRegistrationAuthority struct {
	register verifiedHostRegistrationContext
	revoke   verifiedHostRevocationContext
	err      error
}

func (a syntheticHostRegistrationAuthority) ResolveVerifiedHostRegistration(context.Context, *gorm.DB, hostRegistrationIntent) (verifiedHostRegistrationContext, error) {
	return a.register, a.err
}
func (a syntheticHostRegistrationAuthority) ResolveVerifiedHostRevocation(context.Context, *gorm.DB, hostRevocationIntent) (verifiedHostRevocationContext, error) {
	return a.revoke, a.err
}

type hostEvidenceFixture struct {
	f *selectionDBFixture
	s *hostRegistrationEvidenceStore
	i hostRegistrationIntent
	a syntheticHostRegistrationAuthority
}

func newHostEvidenceFixture(t *testing.T) hostEvidenceFixture {
	t.Helper()
	f := newSelectionDB(t, 4)
	if err := f.db.Exec("CREATE TABLE users (id varchar(36) PRIMARY KEY,status varchar(2),auth_version bigint NOT NULL,authority varchar(50),tenant_id varchar(36))").Error; err != nil {
		t.Fatal(err)
	}
	if err := f.db.Exec("INSERT INTO users VALUES (?,?,?,?,?)", "fixture-host-actor", "N", 7, "SYS_ADMIN", "fixture-account-tenant").Error; err != nil {
		t.Fatal(err)
	}
	ddl := filepath.Join("testdata", "selection_dialects", "host_registration_evidence.sql")
	selectionExecDDL(t, f.db, ddl)
	selectionExecDDL(t, f.db, ddl)
	i := hostRegistrationIntent{PlatformTenantID, uuid.NewString(), "fixture-host", "synthetic-challenge"}
	actor := hostRegistrationActor{"fixture-host-actor", "fixture-account-tenant", 7, "SYS_ADMIN", false, time.Now().Add(time.Hour)}
	v := verifiedHostRegistrationContext{i, actor, "host-store-observation-v1", localHostStoreObservation{i.HostLabel, 1, "local-store-only"}, "synthetic-deployment-anchor", "synthetic-state-lineage", "synthetic-daemon-epoch", "synthetic-daemon-scope-proof", "synthetic-challenge-receipt"}
	return hostEvidenceFixture{f, &hostRegistrationEvidenceStore{func() *gorm.DB { return f.db }}, i, syntheticHostRegistrationAuthority{register: v}}
}
func (x hostEvidenceFixture) variant(label string) (hostRegistrationIntent, syntheticHostRegistrationAuthority) {
	id := uuid.NewString()
	i := hostRegistrationIntent{PlatformTenantID, id, label, "synthetic-challenge-" + id}
	a := x.a
	a.register.Intent = i
	a.register.Observation.HostID = label
	a.register.DeploymentAnchorReference = "synthetic-deploy-" + id
	a.register.StateLineageReference = "synthetic-lineage-" + id
	a.register.DaemonEpochReference = "synthetic-epoch-" + id
	a.register.DaemonScopeProofReference = "synthetic-scope-" + id
	a.register.ChallengeReceiptReference = "synthetic-receipt-" + id
	return i, a
}
func TestHostEvidenceOneRegistrationAndRetainedRevocation(t *testing.T) {
	ctx := context.Background()
	x := newHostEvidenceFixture(t)
	// Case alias of deterministic label still collides when verifier claims
	// different synthetic lineage/daemon evidence. Never automatic rebind.
	other, a2 := x.variant(strings.ToUpper(x.i.HostLabel))
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	var r1, r2 hostRegistrationRecord
	var e1, e2 error
	go func() { defer wg.Done(); <-start; r1, e1 = x.s.stage(ctx, x.a, x.i) }()
	go func() { defer wg.Done(); <-start; r2, e2 = x.s.stage(ctx, a2, other) }()
	close(start)
	wg.Wait()
	if (e1 == nil) == (e2 == nil) || countRows(t, x.f.db, &hostRegistrationRow{}) != 1 {
		t.Fatal("expected one immutable host registration", e1, e2)
	}
	r := r1
	if e1 != nil {
		r = r2
	}
	if !canonicalUUID(r.RegistrationID) || !canonicalUUID(r.RegistrationEpoch) || r.RegistrationID == r.RegistrationEpoch || r.RegistrationEpoch == r.Context.DaemonEpochReference {
		t.Fatal("not distinct CE evidence identifiers")
	}
	got, state, rev, err := x.s.read(ctx, r.RegistrationID, r.RegistrationEpoch)
	if err != nil || state != hostRegistrationRecorded || rev != 1 || got.Context.Observation.Scope != "local-store-only" {
		t.Fatal("missing registration evidence", err)
	}
	// Every independent stable proof remains unique under a different label.
	for _, mut := range []func(*verifiedHostRegistrationContext){
		func(v *verifiedHostRegistrationContext) {
			v.DeploymentAnchorReference = r.Context.DeploymentAnchorReference
		},
		func(v *verifiedHostRegistrationContext) { v.StateLineageReference = r.Context.StateLineageReference },
		func(v *verifiedHostRegistrationContext) { v.DaemonEpochReference = r.Context.DaemonEpochReference },
		func(v *verifiedHostRegistrationContext) {
			v.DaemonScopeProofReference = r.Context.DaemonScopeProofReference
		},
		func(v *verifiedHostRegistrationContext) {
			v.ChallengeReceiptReference = r.Context.ChallengeReceiptReference
		},
	} {
		i, a := x.variant("other-label")
		mut(&a.register)
		if _, err = x.s.stage(ctx, a, i); err == nil {
			t.Fatal("reused external anchor accepted")
		}
	}
	// Competing exact revocation requests; only one retained CAS tombstone.
	i := hostRevocationIntent{PlatformTenantID, r.RegistrationID, r.RegistrationEpoch, uuid.NewString(), 1}
	a := x.a
	a.revoke = verifiedHostRevocationContext{i, r.Context.Actor}
	i2 := i
	i2.OperationID = uuid.NewString()
	a3 := a
	a3.revoke.Intent = i2
	if err = x.s.revoke(ctx, nil, i); err == nil {
		t.Fatal("absent revoke verifier accepted")
	}
	start = make(chan struct{})
	wg.Add(2)
	go func() { defer wg.Done(); <-start; e1 = x.s.revoke(ctx, a, i) }()
	go func() { defer wg.Done(); <-start; e2 = x.s.revoke(ctx, a3, i2) }()
	close(start)
	wg.Wait()
	if (e1 == nil) == (e2 == nil) {
		t.Fatal("expected one revocation winner", e1, e2)
	}
	reopenedDB := openSelectionTestDB(t, x.f.path)
	reopened := hostRegistrationEvidenceStore{func() *gorm.DB { return reopenedDB }}
	after, state, rev, err := reopened.read(ctx, r.RegistrationID, r.RegistrationEpoch)
	if err != nil || state != hostRegistrationRevoked || rev != 2 || after.RegistrationID != r.RegistrationID || after.Context.DeploymentAnchorReference != r.Context.DeploymentAnchorReference || after.RegistrationEpoch != r.RegistrationEpoch {
		t.Fatal("reopened original evidence lost", err)
	}
	fresh, a4 := x.variant(r.Context.Intent.HostLabel)
	if _, err = reopened.stage(ctx, a4, fresh); err == nil {
		t.Fatal("same label silently rebound after revocation/loss")
	}
	for _, mut := range []func(*verifiedHostRegistrationContext){
		func(v *verifiedHostRegistrationContext) {
			v.DeploymentAnchorReference = r.Context.DeploymentAnchorReference
		},
		func(v *verifiedHostRegistrationContext) { v.DaemonEpochReference = r.Context.DaemonEpochReference },
		func(v *verifiedHostRegistrationContext) { v.StateLineageReference = r.Context.StateLineageReference },
	} {
		fresh, a4 := x.variant("replacement-label")
		mut(&a4.register)
		if _, err = reopened.stage(ctx, a4, fresh); err == nil {
			t.Fatal("retired external anchor silently rebound")
		}
	}

	if err = reopened.revoke(ctx, a, i); err == nil {
		t.Fatal("revocation replay accepted")
	}
	if _, _, _, err = reopened.read(ctx, r.RegistrationID, uuid.NewString()); err == nil {
		t.Fatal("wrong registration epoch accepted")
	}
	if countRows(t, reopenedDB, &hostRegistrationRow{}) != 1 || countRows(t, reopenedDB, &Installation{}) != 1 {
		t.Fatal("unexpected host/install allocation")
	}
	t.Log("PASS canonical host/anchor claims one winner, immutable reopened registration/tombstone, silent rebind denied")
}
func TestHostEvidenceVerifierAndAtomicRollback(t *testing.T) {
	ctx := context.Background()
	x := newHostEvidenceFixture(t)
	if _, err := x.s.stage(ctx, nil, x.i); err == nil {
		t.Fatal("missing verifier accepted")
	}
	if _, err := x.s.stage(ctx, syntheticHostRegistrationAuthority{err: errors.New("unknown independent anchor")}, x.i); err == nil {
		t.Fatal("ambiguous verifier accepted")
	}
	for _, mut := range []func(*verifiedHostRegistrationContext){
		func(v *verifiedHostRegistrationContext) { v.Intent.HostLabel = "wrong" },
		func(v *verifiedHostRegistrationContext) { v.Observation.HostID = "wrong" },
		func(v *verifiedHostRegistrationContext) { v.Observation.Scope = "no-history" },
		func(v *verifiedHostRegistrationContext) { v.Observation.StateSchemaVersion++ },
		func(v *verifiedHostRegistrationContext) { v.Actor.AuthVersion++ },
		func(v *verifiedHostRegistrationContext) { v.Actor.AccountTenant = "foreign" },
		func(v *verifiedHostRegistrationContext) { v.Actor.Delegated = true },
		func(v *verifiedHostRegistrationContext) { v.DeploymentAnchorReference = "" },
		func(v *verifiedHostRegistrationContext) { v.StateLineageReference = "" },
		func(v *verifiedHostRegistrationContext) { v.DaemonEpochReference = "" },
		func(v *verifiedHostRegistrationContext) { v.DaemonScopeProofReference = "" },
		func(v *verifiedHostRegistrationContext) { v.ChallengeReceiptReference = "" },
	} {
		a := x.a
		mut(&a.register)
		if _, err := x.s.stage(ctx, a, x.i); err == nil {
			t.Fatal("incomplete/foreign context accepted")
		}
	}
	const hook = "fixture:host-create-deny"
	stop := errors.New("synthetic insert denial")
	if err := x.f.db.Callback().Create().Before("gorm:create").Register(hook, func(tx *gorm.DB) {
		if tx.Statement.Table == "plugin_install_host_registration_evidence" {
			tx.AddError(stop)
		}
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := x.s.stage(ctx, x.a, x.i); !errors.Is(err, stop) {
		t.Fatal("insert failure not returned", err)
	}
	if err := x.f.db.Callback().Create().Remove(hook); err != nil {
		t.Fatal(err)
	}
	const drift = "fixture:host-create-drift"
	changed := false
	if err := x.f.db.Callback().Create().After("gorm:create").Before("gorm:commit_or_rollback_transaction").Register(drift, func(tx *gorm.DB) {
		if tx.Statement.Table == "plugin_install_host_registration_evidence" {
			res := tx.Session(&gorm.Session{NewDB: true}).Exec("UPDATE users SET auth_version=8 WHERE id=?", x.a.register.Actor.ActorID)
			if res.Error != nil || res.RowsAffected != 1 {
				tx.AddError(errors.New("synthetic mutation failed"))
				return
			}
			changed = true
		}
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := x.s.stage(ctx, x.a, x.i); err == nil || !changed {
		t.Fatal("changed actor accepted or not actually mutated")
	}
	if err := x.f.db.Callback().Create().Remove(drift); err != nil {
		t.Fatal(err)
	}
	if countRows(t, x.f.db, &hostRegistrationRow{}) != 0 {
		t.Fatal("failed create left host evidence")
	}
	r, err := x.s.stage(ctx, x.a, x.i)
	if err != nil {
		t.Fatal(err)
	}
	i := hostRevocationIntent{PlatformTenantID, r.RegistrationID, r.RegistrationEpoch, uuid.NewString(), 1}
	a := x.a
	a.revoke = verifiedHostRevocationContext{i, r.Context.Actor}
	bad := a
	bad.revoke.Actor.AuthVersion++
	if err = x.s.revoke(ctx, bad, i); err == nil {
		t.Fatal("stale revoke actor accepted")
	}
	bad = a
	bad.revoke.Intent.RegistrationEpoch = uuid.NewString()
	if err = x.s.revoke(ctx, bad, i); err == nil {
		t.Fatal("wrong epoch revoke accepted")
	}
	const revokeHook = "fixture:host-revoke-deny"
	if err = x.f.db.Callback().Update().Before("gorm:update").Register(revokeHook, func(tx *gorm.DB) {
		if tx.Statement.Table == "plugin_install_host_registration_evidence" {
			tx.AddError(stop)
		}
	}); err != nil {
		t.Fatal(err)
	}
	if err = x.s.revoke(ctx, a, i); !errors.Is(err, stop) {
		t.Fatal("expected revoke rollback", err)
	}
	if err = x.f.db.Callback().Update().Remove(revokeHook); err != nil {
		t.Fatal(err)
	}
	_, state, rev, err := x.s.read(ctx, r.RegistrationID, r.RegistrationEpoch)
	if err != nil || state != hostRegistrationRecorded || rev != 1 {
		t.Fatal("failed revoke altered evidence", err)
	}
	const revokeDrift = "fixture:host-revoke-drift"
	changed = false
	if err = x.f.db.Callback().Update().After("gorm:update").Before("gorm:commit_or_rollback_transaction").Register(revokeDrift, func(tx *gorm.DB) {
		if tx.Statement.Table == "plugin_install_host_registration_evidence" {
			res := tx.Session(&gorm.Session{NewDB: true}).Exec("UPDATE users SET auth_version=8 WHERE id=?", a.revoke.Actor.ActorID)
			if res.Error != nil || res.RowsAffected != 1 {
				tx.AddError(errors.New("synthetic revoke actor drift failed"))
				return
			}
			changed = true
		}
	}); err != nil {
		t.Fatal(err)
	}
	if err = x.s.revoke(ctx, a, i); err == nil || !changed {
		t.Fatal("changed revoke actor accepted or not changed")
	}
	if err = x.f.db.Callback().Update().Remove(revokeDrift); err != nil {
		t.Fatal(err)
	}
	_, state, rev, err = x.s.read(ctx, r.RegistrationID, r.RegistrationEpoch)
	if err != nil || state != hostRegistrationRecorded || rev != 1 {
		t.Fatal("post-update revoke rollback failed", err)
	}
	if err = x.s.revoke(ctx, a, i); err != nil {
		t.Fatal(err)
	}
	// A corrupted canonical recorded hash cannot be read as evidence.
	if err = x.f.db.Model(&hostRegistrationRow{}).Where("registration_id = ?", r.RegistrationID).Update("registration_sha256", strings.Repeat("0", 64)).Error; err != nil {
		t.Fatal(err)
	}
	if _, _, _, err = x.s.read(ctx, r.RegistrationID, r.RegistrationEpoch); err == nil {
		t.Fatal("corrupt host record accepted")
	}
	t.Log("PASS absent verifier, host-store-only insufficient, scoped current actor and transaction rollback, revoked history integrity checks")
}
