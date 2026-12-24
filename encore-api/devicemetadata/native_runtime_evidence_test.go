package devicemetadata

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"encore.app/internal/communityclient"
	"encore.dev/beta/errs"
	"github.com/google/uuid"
)

func TestNativeRuntimeStateAndDiagnosticsUseSameEvidencePostgres(t *testing.T) {
	requireDeviceGroupPostgres(t)
	ctx := context.Background()
	tenant, device := testTenantID(), uuid.NewString()
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := insertNativeReadDevice(ctx, tx, tenant, device, "STATE-"+device, "runtime evidence fixture", "{}", true); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, sql := range []string{`DELETE FROM device_access_bindings WHERE tenant_id=$1 AND device_id=$2`, `DELETE FROM devices WHERE tenant_id=$1 AND id=$2`} {
			if _, err := db.Exec(ctx, sql, tenant, device); err != nil {
				t.Error(err)
			}
		}
	})
	// Explicit fixture-only identity mode; production still requires confirmed runtimeRef.
	t.Setenv(runtimeIdentityModeEnv, "identity")
	identity := nativeDeviceReadIdentity{tenantID: tenant, rawTenant: tenant}
	const secret = "fixture-evidence-service-token-for-test-only"
	t.Setenv("TP_MQTT_INPUT_PROFILE", "ingress_v1")
	t.Setenv("TP_BROKER_EVIDENCE_TOKEN", secret)
	t.Run("latest telemetry without binding", func(t *testing.T) {
		t.Setenv(runtimeIdentityModeEnv, "")
		q := nativeReadingQuery{kind: "telemetry", latestOnly: true, page: 1, pageSize: 10}
		got, err := readNativeReadings(ctx, identity, q, device, "latest")
		if err != nil || got.Data.Items == nil || len(got.Data.Items) != 0 || got.Data.Total != 0 ||
			got.Data.Page != 1 || got.Data.PageSize != 10 || got.Meta.RequestID != "latest" {
			t.Fatalf("page=%+v err=%v", got, err)
		}
		if _, err := readNativeReadings(ctx, nativeDeviceReadIdentity{tenantID: testTenantID()}, q, device, "foreign"); errs.Code(err) != errs.NotFound {
			t.Fatalf("foreign device: %v", err)
		}
		q.kind = "attribute"
		if _, err := readNativeReadings(ctx, identity, q, device, "attribute"); err != errRuntimeUnregistered {
			t.Fatalf("attribute: %v", err)
		}
		t.Setenv(runtimeIdentityModeEnv, "identity")
		if id, allowMissing, err := loadReadingTarget(ctx, identity, device, true); err != nil || !allowMissing || id != device {
			t.Fatalf("identity lookup: %q %v %v", id, allowMissing, err)
		}
	})
	t.Run("unregistered and unavailable are distinct", func(t *testing.T) {
		r := httptest.NewRequest("GET", "/", nil)
		r.Header.Set("Authorization", "Bearer fixture-token")
		readctx := nativeRuntimeReadContext(r)
		t.Setenv(runtimeIdentityModeEnv, "")
		t.Setenv("TP_BROKER_OWNER_URL", "")
		checkUnregistered := func() {
			t.Helper()
			state, err := readNativeRuntimeState(readctx, identity, device, "state")
			if err != nil || state.Data.Connectivity != "unknown" || state.Data.Reason == nil || *state.Data.Reason != "runtime_unregistered" {
				t.Fatalf("state=%v err=%v", state, err)
			}
		}
		checkUnregistered()
		t.Setenv(runtimeIdentityModeEnv, "identity")
		if _, err := readNativeRuntimeState(readctx, identity, device, "state"); err != errBrokerConfig {
			t.Fatalf("missing config: %v", err)
		}
		for _, status := range []int{404, 503} {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status) }))
			defer server.Close()
			t.Setenv("TP_BROKER_OWNER_URL", server.URL)
			if status == 404 {
				checkUnregistered()
			} else if _, err := readNativeRuntimeState(readctx, identity, device, "state"); err == nil || err == errBrokerConfig {
				t.Fatalf("failed read: %v", err)
			}
		}
	})
	for _, tc := range []struct {
		name, status, want, check string
		fresh                     bool
	}{
		{"fresh online", "online", "online", "pass", true},
		{"fresh offline", "offline", "offline", "fail", true},
		{"stale projected online", "online", "unknown", "unknown", false},
		{"no evidence", "unknown", "unknown", "unknown", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				var req struct{ Tenant, Device string }
				if r.URL.Path != "/v1/runtime/evidence" || r.Header.Get("Authorization") != "Bearer "+secret || json.NewDecoder(r.Body).Decode(&req) != nil || req.Tenant != tenant || req.Device != device {
					t.Error("wrong evidence request")
					w.WriteHeader(403)
					return
				}
				json.NewEncoder(w).Encode(map[string]any{"tenant": tenant, "device": device, "status": tc.status, "fresh": tc.fresh, "asOf": time.Now().UTC()})
			}))
			defer server.Close()
			t.Setenv("TP_BROKER_OWNER_URL", server.URL)
			r := httptest.NewRequest("GET", "http://native.test", nil)
			r.Header.Set("Authorization", "Bearer fixture-token")
			readctx := communityclient.WithAuthenticatedReadRequest(ctx, r)
			state, err := readNativeRuntimeState(readctx, identity, device, "state")
			if err != nil {
				t.Fatal(err)
			}
			if state.Data.Connectivity != tc.want || state.Data.ObservedAt != nil || state.Data.AppliedConfigurationGeneration != nil {
				t.Fatalf("invented runtime evidence: %+v", state.Data)
			}
			now := time.Now().UTC()
			diagnostic, err := readNativeDiagnostics(readctx, identity, nativeDiagnosticsQuery{from: now.Add(-time.Hour), to: now, limit: 5}, device, "diag", now, func(ctx context.Context) (string, error) {
				return readNativeConnectivity(ctx, identity, device)
			})
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, check := range diagnostic.Data.Checks {
				if check.Stage == "connection" {
					found = true
					if check.State != tc.check {
						t.Fatalf("diagnostic differs: %+v", check)
					}
				}
			}
			if !found || calls != 2 {
				t.Fatalf("connection check missing/calls=%d", calls)
			}
			if _, err := readNativeRuntimeState(readctx, nativeDeviceReadIdentity{tenantID: testTenantID()}, device, "foreign"); err == nil || calls != 2 {
				t.Fatal("foreign tenant reached runtime")
			}
		})
	}
}
