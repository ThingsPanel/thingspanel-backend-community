package devicemetadata

import (
	"context"
	"encoding/json"
	"github.com/google/uuid"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestNativeRuntimeRegistrationRequiresOwnerConfirmation(t *testing.T) {
	requireDeviceGroupPostgres(t)
	ctx := context.Background()
	tenant := testTenantID()
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	id := insertCredentialSchemaDevice(t, ctx, tx, tenant)
	if _, err = tx.Exec(ctx, `UPDATE devices SET device_number=$2,administrative_state='enabled' WHERE id=$1`, id, id); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(ctx, `INSERT INTO device_access_bindings(tenant_id,device_id,direct_access,device_parameters,updated_by) VALUES($1,$2,$3::jsonb,'{}','test')`, tenant, id, validNativeDirectAccess); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	defer db.Exec(ctx, `DELETE FROM device_access_bindings WHERE tenant_id=$1 AND device_id=$2`, tenant, id)
	confirm := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+strings.Repeat("x", 32) || r.Header.Get("X-Automation-Tenant") != tenant || r.Header.Get("X-Automation-Deployment") != "dep" {
			t.Error("service identity missing")
			w.WriteHeader(401)
			return
		}
		var body map[string]string
		json.NewDecoder(r.Body).Decode(&body)
		if body["deviceId"] != id || body["voucher"] != `{"username":"secret"}` {
			t.Error("runtime registration changed identity or credential")
		}
		if !confirm {
			w.WriteHeader(409)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"code": 200, "data": map[string]any{"deviceId": id, "eventId": body["eventId"], "activationState": "active", "activatedAt": "2026-11-01T00:00:00Z"}})
	}))
	defer server.Close()
	t.Setenv("TP_RUNTIME_OWNER_URL", server.URL)
	t.Setenv("TP_AUTOMATION_SERVICE_TOKEN", strings.Repeat("x", 32))
	t.Setenv("TP_SOURCE_DEPLOYMENT_ID", "dep")
	item := runtimeOutboxItem{EventID: uuid.NewString(), TenantID: tenant, DeviceID: id, Generation: 1}
	change := credentialChangeDesired{Change: "activation", CredentialID: uuid.NewString()}
	t.Setenv(runtimeIdentityModeEnv, "identity")
	if got, err := lookupRuntimeDeviceID(ctx, tenant, id); err != nil || got != id {
		t.Fatal("identity lookup failed", err)
	}
	for _, kind := range []string{"rotation", "revocation"} {
		if result, handled := applyOwnerCredential(ctx, item, credentialChangeDesired{Change: kind}, ""); !handled || result.FailureCode != "RUNTIME_NOT_OWNED" {
			t.Fatalf("unowned %s escaped native dispatch: %+v", kind, result)
		}
	}
	if result, handled := applyOwnerCredential(ctx, item, change, `{"username":"secret"}`); !handled || result.FailureCode != "RUNTIME_REGISTRATION_UNCONFIRMED" || !result.Retryable {
		t.Fatalf("unconfirmed activation: %+v", result)
	}
	var count int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM device_access_bindings WHERE tenant_id=$1 AND device_id=$2 AND runtime_namespace IS NOT NULL`, tenant, id).Scan(&count); err != nil || count != 0 {
		t.Fatal("unconfirmed runtimeRef written", err)
	}
	confirm = true
	if result, handled := applyOwnerCredential(ctx, item, change, `{"username":"secret"}`); !handled || !result.Applied {
		t.Fatalf("first activation failed: %+v", result)
	}
	t.Setenv("TP_SOURCE_DEPLOYMENT_ID", "other")
	if result, handled := applyOwnerCredential(ctx, item, change, `{"username":"secret"}`); !handled || result.FailureCode != "RUNTIME_REGISTRATION_UNCONFIRMED" {
		t.Fatalf("foreign deployment replaced identity: %+v", result)
	}
	t.Setenv("TP_SOURCE_DEPLOYMENT_ID", "dep")
	if err := registerNativeMQTTRuntime(ctx, item, change, `{"username":"secret"}`); err != nil {
		t.Fatalf("confirmed registration retry failed: %v", err)
	}
	var activation, source string
	var at time.Time
	if err := db.QueryRow(ctx, `SELECT activation_state,activation_time_source,activated_at FROM devices WHERE tenant_id=$1 AND id=$2`, tenant, id).Scan(&activation, &source, &at); err != nil || activation != "active" || source != "runtime_confirmation" || at.UTC().Format(time.RFC3339) != "2026-11-01T00:00:00Z" {
		t.Fatalf("activation fact not projected: %s %s %v %v", activation, source, at, err)
	}
	if owned, err := isOwnedNativeRuntime(ctx, tenant, id); err != nil || !owned {
		t.Fatalf("confirmed runtime owner was not recognized: owned=%v err=%v", owned, err)
	}
	if owned, err := isOwnedNativeRuntime(ctx, testTenantID(), id); err != nil || owned {
		t.Fatalf("cross tenant ownership detected: owned=%v err=%v", owned, err)
	}
	if owned, err := isOwnedNativeRuntime(ctx, tenant, "not-a-uuid"); err == nil || owned {
		t.Fatal("ownership SQL error must not be swallowed")
	}

	runtimeID, err := lookupRuntimeDeviceID(ctx, tenant, id)
	if err != nil || runtimeID != id {
		t.Fatal("confirmed UUID not recorded", err)
	}
}
