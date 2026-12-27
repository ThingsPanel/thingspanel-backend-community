package api

import (
	"net/http/httptest"
	"project/pkg/endpoint"
	"strings"
	"testing"
)

func TestAutomationOwnerAuthRunsBeforeDeviceOrCommandProcessing(t *testing.T) {
	t.Setenv("GOTP_AUTOMATION_TOKEN", strings.Repeat("x", 32))
	t.Setenv("GOTP_AUTOMATION_DEPLOYMENT_ID", "deployment-a")
	router := endpoint.NewCatalog()
	RegisterAutomationOwnerRoutes(router, nil)
	for _, path := range []string{"/internal/automation/controls/one/bindings", "/internal/automation/controls/one/executions", "/internal/automation/devices", "/internal/automation/runtime-devices/register", "/internal/automation/runtime-modbus/disable", "/internal/automation/api/v1/telemetry/datas/pub"} {
		method := "GET"
		if strings.HasSuffix(path, "/executions") || strings.Contains(path, "/pub") || strings.Contains(path, "/register") || strings.HasSuffix(path, "/disable") {
			method = "POST"
		}
		r := httptest.NewRequest(method, path, strings.NewReader(`{"device_id":"forged"}`))
		r.Header.Set("Authorization", "Bearer browser-jwt")
		r.Header.Set("X-Automation-Deployment", "deployment-a")
		r.Header.Set("X-Automation-Tenant", "tenant-a")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != 401 {
			t.Fatalf("unauthenticated owner reached processing: %d", w.Code)
		}
	}
}

func TestAutomationOwnerCannotCreateModbusProjection(t *testing.T) {
	router := endpoint.NewCatalog()
	RegisterAutomationOwnerRoutes(router, nil)
	r := httptest.NewRequest("POST", "/internal/automation/runtime-modbus/project", strings.NewReader(`{"deviceKind":"gateway"}`))
	w := httptest.NewRecorder()
	router.ServeHTTP(w, r)
	if w.Code != 404 {
		t.Fatalf("retired activation path is still registered: %d", w.Code)
	}
}
