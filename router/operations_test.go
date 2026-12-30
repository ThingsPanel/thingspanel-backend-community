package router

import (
	"net/http/httptest"
	"project/pkg/endpoint"
	"strings"
	"testing"
)

// Exercise the complete method table without invoking any business handlers.
// A new literal next to a path parameter must not steal a sibling operation.
func TestCommunityOperationSelection(t *testing.T) {
	t.Setenv("AUTOMATION_COMPAT_MODE", "shadow")
	t.Setenv("AUTOMATION_CORE_BASE_URL", "http://127.0.0.1:4000")
	t.Setenv("AUTOMATION_COMPAT_SUNSET", "2099-01-01")
	routes := Patterns()
	required := map[string]bool{
		"PUT /api/v1/device/active":                        true,
		"POST /api/v1/device/gateway-register":             true,
		"POST /api/v1/device/gateway-sub-register":         true,
		"GET /api/v1/device/online/status/ws/batch":        true,
		"POST /api/v1/plugin/commands/claim":               true,
		"POST /api/v1/plugin/commands/complete":            true,
		"POST /api/v1/file/up":                             true,
		"GET /api/v1/events":                               true,
		"GET /files/*filepath":                             true,
		"GET /api/v1/notification/source-members/:id":      true,
		"POST /internal/automation/api/v1/:kind/datas/pub": true,
	}
	mux := endpoint.NewScope()
	for _, route := range routes {
		delete(required, route.Method+" "+route.Path)
		switch strings.SplitN(strings.TrimPrefix(route.Path, "/api/v1/"), "/", 2)[0] {
		case "compat", "alarm", "scene", "scene_automations":
			t.Fatalf("retired route registered: %s", route.Path)
		}
		switch route.Path {
		case "/api/v1/login", "/api/v1/user/detail", "/api/v1/user/refresh", "/api/v1/user/transform", "/api/v1/user/logout", "/api/v1/verification/code", "/api/v1/reset/password", "/api/v1/tenant/super-admin/init", "/api/v1/notification/session-context", "/api/v1/auth/session-status", "/api/v1/automation/runtime", "/api/v1/device/online/status/ws", "/api/v1/tenant/market-register":
			t.Fatalf("retired compatibility operation registered: %s", route.Path)
		}
		mux.Handle(route.Method, route.Path, func(c *endpoint.Call) {
			c.Header("Selected", c.FullPath())
			for _, part := range strings.Split(route.Path, "/") {
				if strings.HasPrefix(part, ":") && c.Param(part[1:]) != "sample-id" {
					t.Errorf("missing path parameter %s in %s", part, route.Path)
				}
			}
		})
	}
	for operation := range required {
		t.Errorf("missing current operation: %s", operation)
	}
	listener := mux.HTTPHandler()
	retired := httptest.NewRecorder()
	listener.ServeHTTP(retired, httptest.NewRequest("POST", "/api/v1/device/auth", nil))
	if retired.Header().Get("Selected") != "" || (retired.Code != 404 && retired.Code != 405) {
		t.Fatalf("retired device template authentication matched %q (HTTP %d)", retired.Header().Get("Selected"), retired.Code)
	}
	for _, route := range routes {
		parts := strings.Split(route.Path, "/")
		for i, part := range parts {
			if strings.HasPrefix(part, ":") {
				parts[i] = "sample-id"
			}
			if strings.HasPrefix(part, "*") {
				parts[i] = "path/to/asset"
			}
		}
		w := httptest.NewRecorder()
		listener.ServeHTTP(w, httptest.NewRequest(route.Method, strings.Join(parts, "/"), nil))
		if got := w.Header().Get("Selected"); got != route.Path {
			t.Errorf("%s %s selected %q (HTTP %d)", route.Method, route.Path, got, w.Code)
		}
	}
}
