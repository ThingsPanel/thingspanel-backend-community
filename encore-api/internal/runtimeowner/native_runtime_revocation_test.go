package runtimeowner

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"encore.app/internal/runtimeowner/model"
	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestLostRegistrationReceiptRevocation(t *testing.T) {
	dsn := os.Getenv("TP_RUNTIME_REVOCATION_TEST_DSN")
	if dsn == "" {
		t.Skip("set TP_RUNTIME_REVOCATION_TEST_DSN to an isolated PostgreSQL fixture")
	}
	db, e := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Discard})
	if e != nil {
		t.Fatal(e)
	}
	pool, e := db.DB()
	if e != nil {
		t.Fatal(e)
	}
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	exec := func(q string, args ...any) { t.Helper(); must(db.Exec(q, args...).Error) }
	schema := "revoke_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	exec("CREATE SCHEMA " + schema)
	defer exec("DROP SCHEMA " + schema + " CASCADE")
	exec("SET search_path TO " + schema)
	must(db.Migrator().CreateTable(&model.Device{}, &model.DeviceIDReservation{}, &nativeRuntimeRegistration{}, &nativeCredentialHistory{}, &nativeCredentialEvent{}))
	exec("ALTER TABLE native_runtime_credential_events ALTER COLUMN event_id TYPE uuid USING event_id::uuid")
	exec("ALTER TABLE native_runtime_registrations ALTER COLUMN credential_id TYPE uuid USING credential_id::uuid, ALTER COLUMN native_tenant_id TYPE uuid USING native_tenant_id::uuid")
	exec("CREATE TABLE users(tenant_id text); INSERT INTO users VALUES('a'),('b')")
	exec("CREATE TABLE native_runtime_credential_leases(device_id text,tenant_id text,voucher_sha256 text,expires_at timestamptz,revoked_ack_at timestamptz)")
	ctx := context.Background()
	tenant := nativeTenantIdentity("a")
	a := NativeRuntimeRegistration{DeviceID: uuid.NewString(), CredentialID: uuid.NewString(), EventID: uuid.NewString(), Change: "activation", DeviceNumber: "test", Voucher: `{"username":"fixture"}`}
	register := func(v NativeRuntimeRegistration) error { return RegisterNativeRuntime(ctx, db, tenant, "lab", v) }
	must(register(a))
	exec("INSERT INTO native_runtime_credential_leases SELECT device_id,tenant_id,voucher_sha256,now()+interval '1 hour',NULL FROM native_runtime_registrations")
	confirm := func() error { return ConfirmNativeCredentialRevocation(ctx, db, a.DeviceID) }
	// The registration transaction committed but its acknowledgement failed.
	exec("ALTER TABLE native_runtime_credential_leases RENAME TO unavailable_leases")
	if confirm() == nil {
		t.Fatal("missing lease store was acknowledged")
	}
	exec("ALTER TABLE unavailable_leases RENAME TO native_runtime_credential_leases")
	wrong := a
	wrong.EventID = uuid.NewString()
	if _, err := ConfirmNativeRuntimeActivation(ctx, db, tenant, "lab", wrong); err == nil {
		t.Fatal("unrelated event confirmed")
	}
	_, e = ConfirmNativeRuntimeActivation(ctx, db, tenant, "lab", a)
	must(e)
	r := a
	r.Change = "revocation"
	r.EventID = uuid.NewString()
	for _, pair := range [][2]string{{nativeTenantIdentity("b"), "lab"}, {tenant, "foreign"}} {
		if !errors.Is(RegisterNativeRuntime(ctx, db, pair[0], pair[1], r), ErrNativeRegistrationConflict) {
			t.Fatal("foreign revoke accepted")
		}
		if _, e = ConfirmNativeRuntimeActivation(ctx, db, pair[0], pair[1], a); e == nil {
			t.Fatal("foreign confirmation accepted")
		}
	}
	must(register(r))
	if confirm() == nil {
		t.Fatal("unacknowledged live lease")
	}
	exec("UPDATE native_runtime_credential_leases SET revoked_ack_at=now() WHERE tenant_id='a'")
	exec("INSERT INTO native_runtime_credential_leases VALUES (?,'b','other',now()-interval '1 hour',NULL),(?,'b','other',now()+interval '1 hour',NULL)", a.DeviceID, a.DeviceID)
	state := func(active bool) string {
		var result struct {
			Active bool
			Stamp  string
		}
		must(db.Raw("SELECT r.active,r.xmin::text||':'||d.xmin::text AS stamp FROM native_runtime_registrations r JOIN devices d ON d.id=r.device_id WHERE r.device_id=?", a.DeviceID).Take(&result).Error)
		if result.Active != active {
			t.Fatal("unexpected registration state")
		}
		return result.Stamp
	}
	stamp := state(false)
	r.Voucher = `{"username":"another-placeholder"}`
	must(register(r))
	must(confirm())
	must(register(a))
	if _, e = ConfirmNativeRuntimeActivation(ctx, db, tenant, "lab", a); e == nil {
		t.Fatal("revoked activation confirmed")
	}
	if state(false) != stamp {
		t.Fatal("replay changed state")
	}
	next := a
	next.EventID = uuid.NewString()
	next.CredentialID = uuid.NewString()
	next.Voucher = `{"username":"new-fixture"}`
	must(register(next))
	stamp = state(true)
	stale := r
	stale.EventID = uuid.NewString()
	must(register(stale))
	must(register(stale))
	if state(true) != stamp {
		t.Fatal("old revocation rewrote active replacement")
	}
	stale.CredentialID = next.CredentialID
	if !errors.Is(register(stale), ErrNativeRegistrationConflict) {
		t.Fatal("event content mismatch accepted")
	}
	var n int64
	must(db.Table("native_runtime_credential_events").Count(&n).Error)
	if n != 4 {
		t.Fatal(n)
	}
	must(db.Table("native_runtime_credential_leases").Where("tenant_id='b'").Count(&n).Error)
	if n != 2 {
		t.Fatal("foreign leases modified")
	}
}
