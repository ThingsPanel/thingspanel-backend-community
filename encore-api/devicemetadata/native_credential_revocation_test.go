package devicemetadata

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestRevocationDispatchAndConfirmation(t *testing.T) {
	requireDeviceGroupPostgres(t)
	t.Run("direct", func(t *testing.T) { testNativeRevocation(t, false) })
	t.Run("after queued rotation", func(t *testing.T) { testNativeRevocation(t, true) })
}

func testNativeRevocation(t *testing.T, rotate bool) {
	ctx := context.Background()
	deployment := "revocation-test"
	t.Setenv("TP_SOURCE_DEPLOYMENT_ID", deployment)
	tenant, credential := testTenantID(), uuid.NewString()
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	device := insertCredentialSchemaDevice(t, ctx, tx, tenant)
	provider := uuid.NewSHA1(uuid.NameSpaceOID, []byte("thingspanel/community/runtime/"+deployment)).String()
	if _, err := tx.Exec(ctx, `UPDATE devices SET device_number=$2 WHERE id=$1`, device, device); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO device_access_bindings(tenant_id,device_id,direct_access,device_parameters,updated_by,
		runtime_provider_id,runtime_namespace,runtime_external_id) VALUES ($1,$2,$3::jsonb,'{}','test',$4,'community',$5)`,
		tenant, device, validNativeDirectAccess, provider, device); err != nil {
		t.Fatal(err)
	}
	insertCredentialSchemaRow(t, ctx, tx, "active credential", credentialSchemaRow{
		id: credential, tenantID: tenant, deviceID: device, purpose: "device_access", kind: "token",
		status: "active", mode: "verifier", activatedAt: timePointer(time.Now().UTC()),
	})
	replacement := uuid.NewString()
	if rotate {
		insertCredentialSchemaRow(t, ctx, tx, "replacement", credentialSchemaRow{
			id: replacement, tenantID: tenant, deviceID: device, purpose: "device_access", kind: "token",
			status: "pending", mode: "verifier",
		})
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, table := range []string{"metadata_idempotency", "metadata_audit_events", "device_runtime_outbox",
			"device_credentials", "metadata_operations", "device_access_bindings", "devices"} {
			if _, err := db.Exec(ctx, "DELETE FROM "+table+" WHERE tenant_id=$1", tenant); err != nil {
				t.Error(err)
			}
		}
	})
	identity := nativeCredentialWriteIdentity{nativeDeviceReadIdentity: nativeDeviceReadIdentity{tenantID: tenant}, subjectID: "test-revoke"}
	select {
	case <-runtimeOutboxWake:
	default:
	}
	if rotate {
		body := lifecycleBody(t, map[string]any{"expectedDeviceVersion": lifecycleDeviceVersion(t, ctx, tenant, device),
			"replacementCredentialId": replacement, "overlapSeconds": 0})
		if _, err := rotateNativeDeviceCredential(ctx, identity, device, credential, lifecycleKey("rotate"), body, "test-rotate"); err != nil {
			t.Fatalf("queue rotation: %v", err)
		}
		select {
		case <-runtimeOutboxWake:
		default:
			t.Fatal("rotation did not wake the dispatcher")
		}
	}
	revoke := func(key string) (*metadataWriteResponse, error) {
		body := lifecycleBody(t, map[string]any{"expectedDeviceVersion": lifecycleDeviceVersion(t, ctx, tenant, device), "reason": "test"})
		return revokeNativeDeviceCredential(ctx, identity, device, credential, key, body, "test-revoke")
	}
	key := lifecycleKey("revoke")
	if result, err := revoke(key); err != nil || result.Status != 202 {
		t.Fatalf("revoke failed: %v", err)
	}
	select {
	case <-runtimeOutboxWake:
	default:
		t.Fatal("committed revocation did not wake the dispatcher before its next minute tick")
	}
	if replay, err := revoke(key); err != nil || !replay.Replayed {
		t.Fatalf("expected the same durable operation on replay: %v", err)
	}
	if _, err := revoke(lifecycleKey("again")); err == nil {
		t.Fatal("second independent revocation accepted")
	}
	select {
	case <-runtimeOutboxWake:
		t.Fatal("replayed or rejected request woke the dispatcher")
	default:
	}
	check := func(state, code string) {
		t.Helper()
		page, err := readNativeDeviceCredentialSummaries(ctx, identity.nativeDeviceReadIdentity, device, 1, 2, "test-read")
		if err != nil || len(page.Data.Items) == 0 {
			t.Fatalf("read summary: %v", err)
		}
		for _, view := range page.Data.Items {
			if view.ID == credential {
				if view.Status != "revoked" || view.RuntimeConfirmation != state || view.RuntimeFailureCode != code {
					t.Fatalf("expected revoked/%s/%s, got %s/%s/%s", state, code, view.Status, view.RuntimeConfirmation, view.RuntimeFailureCode)
				}
				return
			}
		}
		t.Fatal("missing revoked credential")
	}
	check("pending", "")
	if rotate {
		// A one-row batch must not allow revocation to overtake rotation.
		rotation := &scriptedApplier{byKind: map[string]runtimeApplyOutcome{operationKindCredentialChange: {Applied: true}}}
		if result, err := dispatchRuntimeOutbox(ctx, rotation, 1); err != nil || result.Applied != 1 || !result.recheckRevocation {
			t.Fatalf("full rotation batch did not schedule remaining revocation: %+v %v", result, err)
		}
		check("pending", "")
	}
	// The owner creates a disabled voucher itself. A native revocation must
	// work without reading any credential material, even during a key outage.
	var eventID string
	if err := db.QueryRow(ctx, "SELECT id::text FROM device_runtime_outbox WHERE tenant_id=$1 AND device_id=$2 AND desired->>'change'='revocation'", tenant, device).Scan(&eventID); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		if json.NewDecoder(r.Body).Decode(&body) != nil || body["eventId"] != eventID || body["deviceId"] != device ||
			body["credentialId"] != credential || body["change"] != "revocation" || !strings.Contains(body["voucher"], "revoked-") ||
			r.Header.Get("X-Automation-Tenant") != tenant || r.Header.Get("X-Automation-Deployment") != deployment {
			t.Error("wrong revocation sent to owner")
			w.WriteHeader(400)
			return
		}
		var attempts int
		if err := db.QueryRow(ctx, "SELECT attempts FROM device_runtime_outbox WHERE tenant_id=$1 AND id=$2", tenant, eventID).Scan(&attempts); err != nil {
			t.Error(err)
		}
		if attempts == 0 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"code": 200, "data": map[string]any{"deviceId": device, "eventId": eventID}})
	}))
	defer server.Close()
	t.Setenv("TP_RUNTIME_OWNER_URL", server.URL)
	t.Setenv("TP_AUTOMATION_SERVICE_TOKEN", strings.Repeat("x", 32))
	t.Setenv(credentialKeyringEnv, "")
	applier := communityRuntimeApplier{}
	if summary, err := dispatchRuntimeOutbox(ctx, applier, 1); err != nil || summary.Failed != 1 || !summary.recheckRevocation {
		t.Fatalf("record retryable failure: %+v %v", summary, err)
	}
	check("pending", "RUNTIME_REGISTRATION_UNCONFIRMED")
	if !rotate {
		t.Setenv(backgroundWorkersEnv, "on")
		scheduleRevocationRetry()
		select {
		case <-runtimeOutboxWake:
		case <-time.After(5 * time.Second):
			t.Fatal("retry did not wake the worker")
		}
	}
	if summary, err := dispatchRuntimeOutbox(ctx, applier, 1); err != nil || summary.Applied != 1 || summary.recheckRevocation {
		t.Fatalf("confirm retry: %+v %v", summary, err)
	}
	check("confirmed", "")
	if rotate {
		var active bool
		if err := db.QueryRow(ctx, "SELECT status='active' FROM device_credentials WHERE tenant_id=$1 AND id=$2", tenant, replacement).Scan(&active); err != nil || !active {
			t.Fatalf("revocation displaced a replacement: %v", err)
		}
	}
}

func TestRevocationSummaryNeedsEvidence(t *testing.T) {
	for _, tc := range []struct{ outbox, operation, code, want, wantCode string }{
		{"", "", "", "unknown", ""},
		{"pending", "pending", "", "pending", ""},
		{"applied", "pending", "", "unknown", ""},
		{"failed", "failed", "RUNTIME_REJECTED", "failed", "RUNTIME_REJECTED"},
		{"failed", "pending", "untrusted owner message", "pending", "RUNTIME_FAILED"},
	} {
		view := NativeCredentialSummary{Status: "revoked"}
		view.revocationReceipt(tc.outbox, tc.operation, tc.code)
		if view.RuntimeConfirmation != tc.want || view.RuntimeFailureCode != tc.wantCode {
			t.Errorf("revocation state %s/%s: got %s %s", tc.outbox, tc.operation, view.RuntimeConfirmation, view.RuntimeFailureCode)
		}
	}
}
