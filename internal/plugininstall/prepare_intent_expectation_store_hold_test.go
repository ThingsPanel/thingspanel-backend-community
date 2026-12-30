package plugininstall

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"
	"project/internal/pluginidentity"
)

// Synthetic verifier ONLY: test injection of deterministic actor/host/
// upstream reservation context. No actual identity Issue/Agent/auth grant.
type syntheticPrepareExpectationAuthority struct {
	value   verifiedPrepareExpectationContext
	failure error
}

func (a syntheticPrepareExpectationAuthority) ResolveVerifiedPrepareExpectation(context.Context, *gorm.DB, prepareExpectationKey) (verifiedPrepareExpectationContext, error) {
	return a.value, a.failure
}

type expectationFixture struct {
	f    *selectionDBFixture
	key  prepareExpectationKey
	auth syntheticPrepareExpectationAuthority
}

func newExpectationFixture(t *testing.T) expectationFixture {
	t.Helper()
	ctx := context.Background()
	f := newSelectionDB(t, 4)
	ddl := "CREATE TABLE users (id varchar(36) PRIMARY KEY,status varchar(1) NOT NULL,auth_version bigint NOT NULL,authority varchar(16) NOT NULL,tenant_id varchar(36))"
	if err := f.db.Exec(ddl).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.db.AutoMigrate(&pluginidentity.Record{}, &effectGateRow{}); err != nil {
		t.Fatal(err)
	}
	ddlPath := filepath.Join("testdata", "selection_dialects", "prepare_expectation.sql")
	selectionExecDDL(t, f.db, ddlPath)
	selectionExecDDL(t, f.db, ddlPath)
	// Platform scope matches actual managed install, not owner's account tenant.
	if err := f.db.Model(&Installation{}).Where("id = ?", f.row.ID).Update("tenant_id", PlatformTenantID).Error; err != nil {
		t.Fatal(err)
	}
	f.row.TenantID = PlatformTenantID
	p := proofFixture()
	p.Version = "2.0.0"
	gate := NewEffectGateStore(func() *gorm.DB { return f.db })
	if err := gate.StageLegacyIdle(ctx, PlatformTenantID, f.row.ID, f.row.OpID, 4); err != nil {
		t.Fatal(err)
	}
	in := makeBegin(f, 0, 4, 5, p)
	_, rec, err := gate.ReserveSelected(ctx, PlatformTenantID, in, 0)
	if err != nil {
		t.Fatal(err)
	}
	// Explicit test-only injected target state; not CE/Agent generation acceptance.
	if err = f.db.Model(&Installation{}).Where("id = ?", f.row.ID).Updates(map[string]any{"generation": rec.Generation, "op_id": rec.OperationID, "state": StateInstalling, "catalog_version": rec.Proof.Version}).Error; err != nil {
		t.Fatal(err)
	}
	key := prepareExpectationKey{PlatformTenantID, cas(rec, 1)}
	if err = f.db.Exec("INSERT INTO users(id,status,auth_version,authority,tenant_id) VALUES (?,?,?,?,?)", "synthetic-actor", "N", 7, "SYS_ADMIN", "synthetic-account-tenant").Error; err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	id := "pri_0123456789abcdef"
	// Actual table shape with explicitly synthetic identity, no Issue() or real credential.
	row := pluginidentity.Record{InstanceID: id, PluginInstance: p.PluginID, ServiceIdentifier: p.ServiceIdentifier, TenantID: PlatformTenantID, Generation: 5, SecretSHA256: strings.Repeat("f", 64), CreatedAt: now.Add(-time.Second), ExpiresAt: now.Add(time.Hour)}
	if err = f.db.Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	reservation := SelectedReservationRequest{SignedEntryReservationCapability, "synthetic-host", p.PluginID, p.ServiceIdentifier, rec.OperationID, 4, 5, "synthetic-key", p}
	prior := SelectedReservationReceipt{reservation, strings.Repeat("c", 64), now.Unix() - 1, now.Unix() + 119, false}
	val := verifiedPrepareExpectationContext{key, "synthetic-actor", "synthetic-account-tenant", 7, "SYS_ADMIN", false, now.Add(time.Hour), "synthetic-host-epoch", "synthetic-host", "synthetic-key", prior, "sha256:" + strings.Repeat("a", 64), id, strings.Repeat("b", 64)}
	return expectationFixture{f, key, syntheticPrepareExpectationAuthority{value: val}}
}
func TestPrepareExpectationTrustedContextAndReopen(t *testing.T) {
	ctx := context.Background()
	x := newExpectationFixture(t)
	if _, err := x.f.store.stagePrepareExpectation(ctx, nil, x.key); err == nil {
		t.Fatal("missing resolver accepted")
	}
	if _, err := x.f.store.readPrepareExpectation(ctx, x.key); err == nil {
		t.Fatal("missing expectation fabricated")
	}
	if _, err := x.f.store.stagePrepareExpectation(ctx, syntheticPrepareExpectationAuthority{failure: errors.New("ambiguous trusted context")}, x.key); err == nil {
		t.Fatal("ambiguous resolver accepted")
	}
	got, err := x.f.store.stagePrepareExpectation(ctx, x.auth, x.key)
	if err != nil {
		t.Fatal(err)
	}
	if got.ExpectedReceiptSHA256 == "" || got.OldIdentitySHA256 != strings.Repeat("c", 64) || got.OldIdentitySHA256 == strings.Repeat("f", 64) {
		t.Fatal("wrong original reservation identity")
	}
	if _, ok := got.expected().expected(); !ok {
		t.Fatal("invalid independently computed digest")
	}
	if _, err = x.f.store.stagePrepareExpectation(ctx, x.auth, x.key); err == nil {
		t.Fatal("immutable replay rewrote prior expectation")
	}
	db := openSelectionTestDB(t, x.f.path)
	reopen := NewSelectionRepo(func() *gorm.DB { return db })
	// Historical exact original key remains readable after actor revocation;
	// independent caller authorization still required, no re-admission.
	if err = db.Exec("UPDATE users SET auth_version=8 WHERE id='synthetic-actor'").Error; err != nil {
		t.Fatal(err)
	}
	again, err := reopen.readPrepareExpectation(ctx, x.key)
	if err != nil || again.ExpectedReceiptSHA256 != got.ExpectedReceiptSHA256 || again.GateClaim != got.GateClaim {
		t.Fatal("historical exact expectation missing", err)
	}
	foreign := x.key
	foreign.Tenant = "foreign"
	if _, err = reopen.readPrepareExpectation(ctx, foreign); err == nil {
		t.Fatal("foreign key accepted")
	}
	stale := x.key
	stale.CAS.ExpectedRevision++
	if _, err = reopen.readPrepareExpectation(ctx, stale); err == nil {
		t.Fatal("wrong original revision accepted")
	}
	if err = db.Model(&prepareExpectationRow{}).Where("selection_id = ?", x.key.CAS.SelectionID).Update("expectation_sha256", strings.Repeat("0", 64)).Error; err != nil {
		t.Fatal(err)
	}
	if _, err = reopen.readPrepareExpectation(ctx, x.key); err == nil {
		t.Fatal("corrupt expectation accepted")
	}
}
func TestPrepareExpectationScopeAndAuthorityDenial(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name  string
		alter func(*expectationFixture)
	}{
		{"wrong-key", func(x *expectationFixture) { x.auth.value.Key.CAS.ExpectedRevision++ }},
		{"delegated", func(x *expectationFixture) { x.auth.value.Delegated = true }},
		{"wrong-authority", func(x *expectationFixture) { x.auth.value.Authority = "TENANT_ADMIN" }},
		{"actor-version", func(x *expectationFixture) { x.auth.value.AuthVersion++ }},
		{"actor-tenant", func(x *expectationFixture) { x.auth.value.ActorTenant = "foreign" }},
		{"missing-host-epoch", func(x *expectationFixture) { x.auth.value.HostEpoch = "" }},
		{"wrong-reservation-host", func(x *expectationFixture) { x.auth.value.PriorReservation.Request.HostID = "other-host" }},
		{"wrong-operation-request-key", func(x *expectationFixture) { x.auth.value.OperationRequestKey = "other-key" }},
		{"wrong-operation", func(x *expectationFixture) { x.auth.value.PriorReservation.Request.OperationID = "wrong" }},
		{"wrong-proof", func(x *expectationFixture) { x.auth.value.PriorReservation.Request.Selection.Version = "wrong" }},
		{"expired-reservation", func(x *expectationFixture) {
			x.auth.value.PriorReservation.CreatedUnix -= 240
			x.auth.value.PriorReservation.ExpiresUnix -= 240
		}},
		{"cancelled-reservation", func(x *expectationFixture) { x.auth.value.PriorReservation.Cancelled = true }},
		{"wrong-identity", func(x *expectationFixture) { x.auth.value.IdentityRecordID = "pri_ffffffffffffffff" }},
		{"missing-authority-context", func(x *expectationFixture) { x.auth.value.AuthorityContextSHA256 = "" }},
		{"expired-account-context", func(x *expectationFixture) { x.auth.value.NotAfter = time.Now().Add(-time.Second) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x := newExpectationFixture(t)
			tc.alter(&x)
			if _, err := x.f.store.stagePrepareExpectation(ctx, x.auth, x.key); err == nil {
				t.Fatal("bad trusted context accepted")
			}
			if countRows(t, x.f.db, &prepareExpectationRow{}) != 0 {
				t.Fatal("bad case committed expectation")
			}
		})
	}
	for _, tc := range []struct{ name, sql string }{
		{"revoked-target", "UPDATE plugin_runtime_identities SET revoked_at=CURRENT_TIMESTAMP"},
		{"foreign-target", "UPDATE plugin_runtime_identities SET tenant_id='foreign'"},
		{"wrong-generation", "UPDATE plugin_runtime_identities SET generation=4"},
		{"wrong-service", "UPDATE plugin_runtime_identities SET service_identifier='foreign'"},
		{"inactive-account", "UPDATE users SET status='D'"},
		{"stale-actor", "UPDATE users SET auth_version=8"},
		{"stale-operation", "UPDATE plugin_installations SET op_id='wrong'"},
		{"stale-gate", "UPDATE plugin_install_effect_gates SET state='uncertain'"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x := newExpectationFixture(t)
			if err := x.f.db.Exec(tc.sql).Error; err != nil {
				t.Fatal(err)
			}
			if _, err := x.f.store.stagePrepareExpectation(ctx, x.auth, x.key); err == nil {
				t.Fatal("stale authoritative state accepted")
			}
			if countRows(t, x.f.db, &prepareExpectationRow{}) != 0 {
				t.Fatal("bad case committed expectation")
			}
		})
	}
}
func TestPrepareExpectationConcurrentOneWinnerAndRollback(t *testing.T) {
	ctx := context.Background()
	x := newExpectationFixture(t)
	const hook = "fixture:deny-expectation"
	injected := errors.New("synthetic insert failure")
	if err := x.f.db.Callback().Create().Before("gorm:create").Register(hook, func(tx *gorm.DB) {
		if tx.Statement.Table == "plugin_install_prepare_intent_expectations" {
			tx.AddError(injected)
		}
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := x.f.store.stagePrepareExpectation(ctx, x.auth, x.key); !errors.Is(err, injected) {
		t.Fatal("expected insert rollback", err)
	}
	if countRows(t, x.f.db, &prepareExpectationRow{}) != 0 {
		t.Fatal("failed insert left receipt")
	}
	if err := x.f.db.Callback().Create().Remove(hook); err != nil {
		t.Fatal(err)
	}
	// Synthetic transaction-local authority change after INSERT; final actual
	// account read must fail and roll back expectation and changed account.
	const staleHook = "fixture:changed-authority-after-insert"
	if err := x.f.db.Callback().Create().After("gorm:create").Register(staleHook, func(tx *gorm.DB) {
		if tx.Statement.Table == "plugin_install_prepare_intent_expectations" {
			tx.Exec("UPDATE users SET auth_version=8 WHERE id='synthetic-actor'")
		}
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := x.f.store.stagePrepareExpectation(ctx, x.auth, x.key); err == nil {
		t.Fatal("changed authority accepted after insert")
	}
	if countRows(t, x.f.db, &prepareExpectationRow{}) != 0 {
		t.Fatal("post-insert denial left record")
	}
	var actual int64
	if err := x.f.db.Raw("SELECT auth_version FROM users WHERE id='synthetic-actor'").Scan(&actual).Error; err != nil || actual != 7 {
		t.Fatal("post-insert authority change not rolled back", err)
	}
	if err := x.f.db.Callback().Create().Remove(staleHook); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var err1, err2 error
	start := make(chan struct{})
	wg.Add(2)
	go func() { defer wg.Done(); <-start; _, err1 = x.f.store.stagePrepareExpectation(ctx, x.auth, x.key) }()
	go func() { defer wg.Done(); <-start; _, err2 = x.f.store.stagePrepareExpectation(ctx, x.auth, x.key) }()
	close(start)
	wg.Wait()
	if (err1 == nil) == (err2 == nil) || countRows(t, x.f.db, &prepareExpectationRow{}) != 1 {
		t.Fatal("expected one immutable winner", err1, err2)
	}
	if _, err := x.f.store.readPrepareExpectation(ctx, x.key); err != nil {
		t.Fatal("winner not readable", err)
	}
	t.Log("PASS exact pending selection one immutable expectation, failed insert rolled back")
}
