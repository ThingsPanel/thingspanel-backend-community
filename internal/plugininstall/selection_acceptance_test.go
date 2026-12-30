package plugininstall

import (
	"context"
	"errors"
	"github.com/google/uuid"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"
)

type acceptanceAuthorizer func(context.Context, selectedEnableIntent) (selectedEnableAuthorization, error)

func (a acceptanceAuthorizer) AuthorizeSuccessfulSelectedEnable(c context.Context, i selectedEnableIntent) (selectedEnableAuthorization, error) {
	return a(c, i)
}

type acceptanceObserver func(context.Context, CurrentSelectionQuery) (string, CurrentSelectionObservation, error)

func (a acceptanceObserver) ObserveAuthenticatedCurrentSelection(c context.Context, q CurrentSelectionQuery) (string, CurrentSelectionObservation, error) {
	return a(c, q)
}
func acceptedFixture(t *testing.T) (*selectionDBFixture, selectedEnableIntent) {
	t.Helper()
	f := newSelectionDB(t, 4)
	if err := f.db.Model(&Installation{}).Where("id = ?", f.row.ID).Update("tenant_id", PlatformTenantID).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.db.Take(&f.row, "id = ?", f.row.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.db.AutoMigrate(&selectedEnableRecord{}); err != nil {
		t.Fatal(err)
	}
	return f, stageSelectedFixture(t, f, 0, 4, 5)
}
func stageSelectedFixture(t *testing.T, f *selectionDBFixture, rev, old, target int64) selectedEnableIntent {
	t.Helper()
	p := proofFixture()
	p.Version = "2.0.0"
	rec, err := f.store.beginUnadmitted(context.Background(), PlatformTenantID, makeBegin(f, rev, old, target, p))
	if err != nil {
		t.Fatal(err)
	}
	// Test fixture only: stage actual installation operation as if prior
	// verified coordinator completed preparation, not a real Agent or migration.
	if err = f.db.Model(&Installation{}).Where("id = ?", f.row.ID).Updates(map[string]any{"generation": target, "catalog_version": p.Version, "op_id": rec.OperationID, "state": StateInstalling, "op_step": "health"}).Error; err != nil {
		t.Fatal(err)
	}
	return selectedEnableIntent{PlatformTenantID, "fixture-sys-admin", cas(rec, rev+1), CurrentSelectionQuery{"fixture-host", p.PluginID, "fixture-key-" + rec.OperationID, "fixture-grant-" + rec.OperationID, uint64(target), p}, strings.Repeat("a", 64), "sha256:" + strings.Repeat("b", 64)}
}
func fixtureAuthorization(i selectedEnableIntent) selectedEnableAuthorization {
	return selectedEnableAuthorization{i, "SYS_ADMIN", false, true, time.Now().Add(time.Minute)}
}
func fixtureObservation(i selectedEnableIntent) CurrentSelectionObservation {
	return CurrentSelectionObservation{i.Query, i.ContainerID, i.PreparationSHA256, strings.Repeat("c", 64)}
}
func fixtureAuthority() acceptanceAuthorizer {
	return func(_ context.Context, i selectedEnableIntent) (selectedEnableAuthorization, error) {
		return fixtureAuthorization(i), nil
	}
}
func fixtureObserver(i selectedEnableIntent) acceptanceObserver {
	return func(_ context.Context, q CurrentSelectionQuery) (string, CurrentSelectionObservation, error) {
		return CurrentSelectionObservationCapability, fixtureObservation(i), nil
	}
}
func getAcceptanceRow(t *testing.T, f *selectionDBFixture) Installation {
	t.Helper()
	var row Installation
	if err := f.db.Take(&row, "id = ?", f.row.ID).Error; err != nil {
		t.Fatal(err)
	}
	return row
}

func TestSelectedEnableReceiptAtomicSuccessRestartAndRetirement(t *testing.T) {
	ctx := context.Background()
	f, i := acceptedFixture(t)
	before := getAcceptanceRow(t, f)
	obs := 0
	a := acceptanceObserver(func(_ context.Context, q CurrentSelectionQuery) (string, CurrentSelectionObservation, error) {
		obs++
		if q != i.Query {
			t.Fatal("wrong query")
		}
		return CurrentSelectionObservationCapability, fixtureObservation(i), nil
	})
	start := time.Now().UnixMilli()
	got, err := f.store.acceptSelectedEnable(ctx, fixtureAuthority(), a, i)
	if err != nil || got.Intent != i || got.Observation != fixtureObservation(i) || got.AcceptedUnixMilli < start || got.AcceptedUnixMilli > time.Now().UnixMilli() {
		t.Fatal("accept", err)
	}
	after := getAcceptanceRow(t, f)
	s := mustSnapshot(t, f)
	if after.State != StateEnabled || after.Health != "ok" || after.OpStep != "" || after.MaintainedAt == nil || after.Generation != before.Generation || after.OpID != before.OpID || after.ConfigPublic != before.ConfigPublic || after.SecretKeys != before.SecretKeys ||
		s.Active == nil || s.Active.ID != i.CAS.SelectionID || s.Pending != nil || s.Revision != 2 || countRows(t, f.db, &selectedEnableRecord{}) != 1 {
		t.Fatal("incorrect checked commit")
	}
	_, digest, err := encodeSelectedEnableReceipt(got)
	if err != nil || digest != s.Active.AppliedReceiptSHA256 {
		t.Fatal("receipt digest")
	}
	// Exact committed replay after process restart; not a second observation,
	// not a new time or new operation.
	db, _ := f.db.DB()
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	f.db = openSelectionTestDB(t, f.path)
	f.store = NewSelectionRepo(func() *gorm.DB { return f.db })
	again, err := f.store.acceptSelectedEnable(ctx, fixtureAuthority(), a, i)
	if err != nil || again != got || obs != 1 || countRows(t, f.db, &selectedEnableRecord{}) != 1 || mustSnapshot(t, f).Revision != 2 {
		t.Fatal("restart receipt changed", err)
	}
	// Explicit next operation keeps prior full receipt through retirement.
	next := stageSelectedFixture(t, f, 2, 5, 6)
	if _, err = f.store.acceptSelectedEnable(ctx, fixtureAuthority(), fixtureObserver(next), next); err != nil {
		t.Fatal(err)
	}
	old, err := f.store.ReadOperation(ctx, PlatformTenantID, f.row.ID, i.CAS.OperationID)
	if err != nil || old.State != SelectionRetired || old.AppliedReceiptSHA256 != digest || countRows(t, f.db, &selectedEnableRecord{}) != 2 || mustSnapshot(t, f).Active.ID != next.CAS.SelectionID {
		t.Fatal("old receipt lost", err)
	}
	var rr selectedEnableRecord
	if err = f.db.Take(&rr, "selection_id = ?", old.ID).Error; err != nil || rr.ReceiptSHA256 != digest {
		t.Fatal("retired receipt missing")
	}
}
func TestSelectedEnableDenialAndRollback(t *testing.T) {
	ctx := context.Background()
	for _, name := range []string{"foreign", "authority", "delegated", "health", "expired", "missing observer", "legacy capability", "foreign observation", "wrong key", "wrong proof", "wrong grant", "wrong container", "wrong payload", "wrong fingerprint", "observer error", "stale revision", "legacy state", "rollback"} {
		t.Run(name, func(t *testing.T) {
			f, i := acceptedFixture(t)
			a := fixtureAuthority()
			o := fixtureObserver(i)
			switch name {
			case "foreign":
				i.Tenant = "foreign"
			case "authority", "delegated", "health", "expired":
				a = func(_ context.Context, q selectedEnableIntent) (selectedEnableAuthorization, error) {
					v := fixtureAuthorization(q)
					switch name {
					case "authority":
						v.Authority = "TENANT_ADMIN"
					case "delegated":
						v.Delegated = true
					case "health":
						v.RegistrationAndHealthVerified = false
					case "expired":
						v.NotAfter = time.Now().Add(-time.Second)
					}
					return v, nil
				}
			case "missing observer":
			case "stale revision":
				i.CAS.ExpectedRevision = 0
			case "legacy state":
				if err := f.db.Model(&Installation{}).Where("id = ?", f.row.ID).Updates(map[string]any{"generation": 4, "state": StateEnabled, "catalog_version": "1.0.0"}).Error; err != nil {
					t.Fatal(err)
				}
			case "rollback":
				if err := f.db.Callback().Update().Before("gorm:update").Register("fixture:selected-enable-fail", func(tx *gorm.DB) {
					if tx.Statement.Table == "plugin_installations" {
						tx.AddError(errors.New("fixture forced installation save failure"))
					}
				}); err != nil {
					t.Fatal(err)
				}
			default:
				o = func(_ context.Context, _ CurrentSelectionQuery) (string, CurrentSelectionObservation, error) {
					v := fixtureObservation(i)
					cap := CurrentSelectionObservationCapability
					switch name {
					case "legacy capability":
						cap = ""
					case "foreign observation":
						v.HostID = "foreign"
					case "wrong key":
						v.RequestKey = "other"
					case "wrong proof":
						v.Proof.EntrySHA256 = strings.Repeat("d", 64)
					case "wrong grant":
						v.GrantID = "other"
					case "wrong container":
						v.ContainerID = strings.Repeat("d", 64)
					case "wrong payload":
						v.PreparationSHA256 = "sha256:" + strings.Repeat("d", 64)
					case "wrong fingerprint":
						v.IdentitySHA256 = "bad"
					case "observer error":
						return "", CurrentSelectionObservation{}, errors.New("fixture unavailable")
					}
					return cap, v, nil
				}
			}
			before := getAcceptanceRow(t, f)
			s := mustSnapshot(t, f)
			var observer CurrentSelectionObserver = o
			if name == "missing observer" {
				observer = nil
			}
			if v, err := f.store.acceptSelectedEnable(ctx, a, observer, i); err == nil || v != (selectedEnableReceipt{}) {
				t.Fatal("invalid acceptance")
			}
			after := getAcceptanceRow(t, f)
			next := mustSnapshot(t, f)
			if !reflect.DeepEqual(before, after) || !reflect.DeepEqual(s, next) || countRows(t, f.db, &selectedEnableRecord{}) != 0 {
				t.Fatal("denial left mutation")
			}
		})
	}
}
func TestSelectedEnableRefusesDigestOnlyActiveHistory(t *testing.T) {
	ctx := context.Background()
	f, i := acceptedFixture(t)
	// Existing generic fixture promotion cannot establish authenticated old
	// receipt; the new path must not silently reinterpret its digest as one.
	if err := f.db.Model(&Installation{}).Where("id = ?", f.row.ID).Update("state", StateEnabled).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.CommitConfirmed(ctx, PlatformTenantID, i.CAS, strings.Repeat("a", 64)); err != nil {
		t.Fatal(err)
	}
	next := stageSelectedFixture(t, f, 2, 5, 6)
	before := getAcceptanceRow(t, f)
	s := mustSnapshot(t, f)
	if _, err := f.store.acceptSelectedEnable(ctx, fixtureAuthority(), fixtureObserver(next), next); !errors.Is(err, ErrSelectionIntegrity) {
		t.Fatal("digest-only history accepted", err)
	}
	if !reflect.DeepEqual(before, getAcceptanceRow(t, f)) || !reflect.DeepEqual(s, mustSnapshot(t, f)) || countRows(t, f.db, &selectedEnableRecord{}) != 0 {
		t.Fatal("digest-only rejection mutated state")
	}
}

// Optional same disposable, no-network PostgreSQL fixture contract used by
// selectionPGOpen. No arbitrary DSN or real deployment.
func TestSelectedEnablePostgresIsolatedTransaction(t *testing.T) {
	ctx := context.Background()
	db := selectionPGOpen(t)
	var tables int64
	if err := db.Raw("SELECT COUNT(*) FROM information_schema.tables WHERE table_schema='public'").Scan(&tables).Error; err != nil || tables != 0 {
		t.Fatal("fixture not empty")
	}
	selectionExecDDL(t, db, filepath.Join("..", "..", "sql", "34.sql"))
	selectionExecDDL(t, db, filepath.Join("testdata", "selection_dialects", "postgres.sql"))
	// Explicit test-only receipt schema; never registered in production.
	if err := db.Exec("CREATE TABLE plugin_install_selected_enable_receipts(selection_id varchar(36) PRIMARY KEY,receipt_json text NOT NULL,receipt_sha256 varchar(64) NOT NULL)").Error; err != nil {
		t.Fatal(err)
	}
	f := &selectionDBFixture{db: db, store: NewSelectionRepo(func() *gorm.DB { return db }), row: Installation{ID: uuid.NewString(), TenantID: PlatformTenantID, PluginID: "sunspec", Generation: 4, CatalogVersion: "1.0.0", State: StateEnabled, Desired: DesiredEnabled, ConfigPublic: `{"fixture":"unchanged"}`, SecretKeys: `["SYNTHETIC_REF"]`, OpID: uuid.NewString()}}
	if err := db.Create(&f.row).Error; err != nil {
		t.Fatal(err)
	}
	i := stageSelectedFixture(t, f, 0, 4, 5)
	receipt, err := f.store.acceptSelectedEnable(ctx, fixtureAuthority(), fixtureObserver(i), i)
	if err != nil {
		t.Fatal(err)
	}
	// Reopen independent actual PostgreSQL connection.
	c, _ := db.DB()
	if err = c.Close(); err != nil {
		t.Fatal(err)
	}
	db = selectionPGOpen(t)
	f.db = db
	f.store = NewSelectionRepo(func() *gorm.DB { return db })
	replay, err := f.store.acceptSelectedEnable(ctx, fixtureAuthority(), fixtureObserver(i), i)
	if err != nil || receipt != replay || countRows(t, db, &selectedEnableRecord{}) != 1 {
		t.Fatal("actual PG replay", err)
	}
	next := stageSelectedFixture(t, f, 2, 5, 6)
	before := getAcceptanceRow(t, f)
	snap := mustSnapshot(t, f)
	// Actual database CHECK deliberately rejects final enabled state for this
	// fixture generation, after the receipt/head/previous-active writes. This
	// is a genuine PostgreSQL statement failure, not GORM callback injection.
	if err = db.Exec("ALTER TABLE plugin_installations ADD CONSTRAINT fixture_enable_failure CHECK (NOT (generation=6 AND state='enabled'))").Error; err != nil {
		t.Fatal(err)
	}
	_, err = f.store.acceptSelectedEnable(ctx, fixtureAuthority(), fixtureObserver(next), next)
	requirePGState(t, err, "23514")
	if !reflect.DeepEqual(before, getAcceptanceRow(t, f)) || !reflect.DeepEqual(snap, mustSnapshot(t, f)) || countRows(t, db, &selectedEnableRecord{}) != 1 {
		t.Fatal("PG rollback failed")
	}
	t.Log("PASS actual PostgreSQL selected receipt transaction, independent reopen exact replay, actual failed final CHECK rolls back new receipt/selection/head and old active")
}
