package platformconfig

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRuntimeOwnerIdentity(t *testing.T) {
	token := strings.Repeat("k", 40)
	tenant := "ac66ee70-bfce-4ccb-a66c-0766a9c77781"
	t.Setenv("TP_AUTOMATION_MODE", "native")
	t.Setenv("TP_SOURCE_DEPLOYMENT_ID", "source")
	t.Setenv("TP_AUTOMATION_SERVICE_TOKEN", token)
	r := httptest.NewRequest("POST", "/", nil)
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("X-Automation-Deployment", "source")
	r.Header.Set("X-Automation-Tenant", tenant)
	if got, dep, ok := runtimeIdentity(r); !ok || got != tenant || dep != "source" {
		t.Fatal("valid owner refused")
	}
	for _, h := range []string{"Authorization", "X-Automation-Deployment", "X-Automation-Tenant"} {
		bad := r.Clone(r.Context())
		bad.Header.Add(h, "other")
		if _, _, ok := runtimeIdentity(bad); ok {
			t.Fatal("duplicate identity accepted", h)
		}
		bad.Header.Del(h)
		if _, _, ok := runtimeIdentity(bad); ok {
			t.Fatal("incomplete identity accepted", h)
		}
	}
	t.Setenv("TP_AUTOMATION_MODE", "legacy")
	if _, _, ok := runtimeIdentity(r); ok {
		t.Fatal("disabled owner accepted")
	}
}
