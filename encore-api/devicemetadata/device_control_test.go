package devicemetadata

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"encore.app/l1-access/authn"
	"encore.dev/beta/auth"
	"encore.dev/et"
	"github.com/google/uuid"
)

func TestControlOwnerForwarding(t *testing.T) {
	defer et.OverrideAuthInfo("", nil)
	tenant, actor, device, key, token := testTenantID(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/internal/automation/controls/"+device+"/executions" || r.Header.Get("Authorization") != "Bearer "+token || r.Header.Get("X-Control-Actor") != actor || r.Header.Get("X-Automation-Tenant") != tenant || r.Header.Get("Idempotency-Key") != key {
			t.Error("incorrect server identity or target")
		}
		w.WriteHeader(202)
		_, _ = w.Write([]byte(`{"code":200,"data":{"state":"accepted","acknowledged":false,"controlId":"power"}}`))
	}))
	defer server.Close()
	t.Setenv("TP_RUNTIME_OWNER_URL", server.URL)
	t.Setenv("TP_AUTOMATION_SERVICE_TOKEN", token)
	t.Setenv("TP_SOURCE_DEPLOYMENT_ID", "isolated")
	for _, tc := range []struct {
		role string
		ids  []string
		key  string
		want int
	}{
		{"TENANT_VIEWER", nil, key, 403},
		{"TENANT_ADMIN", []string{uuid.NewString()}, key, 404},
		{"TENANT_ADMIN", nil, "", 400},
		{"TENANT_ADMIN", []string{device}, key, 202},
	} {
		et.OverrideAuthInfo(auth.UID(actor), &authn.Data{UserID: actor, TenantID: tenant, Roles: []string{tc.role}, AuthorizedDeviceIDs: tc.ids})
		req := httptest.NewRequest("POST", "/", strings.NewReader(`{"revision":"revision","value":false,"controlId":"power"}`))
		req.Header.Set("X-Control-Actor", "caller-supplied")
		req.Header.Set("X-Automation-Tenant", "other")
		if tc.key != "" {
			req.Header.Set("Idempotency-Key", tc.key)
		}
		w := httptest.NewRecorder()
		forwardDeviceControl(w, req, "executions", device)
		if w.Code != tc.want {
			t.Fatalf("status %d want %d", w.Code, tc.want)
		}
	}
	if calls.Load() != 1 {
		t.Fatal("unexpected forwarding")
	}
}
