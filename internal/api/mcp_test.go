package api

import (
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"net/http"
	"net/http/httptest"
	"project/pkg/endpoint"
	"project/pkg/global"
	"strings"
	"testing"
)

func TestMCPGateway(t *testing.T) {
	old := global.DB
	defer func() { global.DB = old }()
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	global.DB = db
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			w.Write([]byte(`{"version":"0.2.0"}`))
			return
		}
		if r.URL.Path != "/mcp" || r.Header.Get("Authorization") != "Bearer session" || r.Header.Get("Cookie") != "" {
			t.Error("unexpected forwarding")
		}
		w.Write([]byte(`{"jsonrpc":"2.0"}`))
	}))
	defer s.Close()
	t.Setenv("TP_MCP_URL", s.URL)
	r := endpoint.NewScope()
	RegisterMCPRoutes(r)
	handler := r.HTTPHandler()
	for _, p := range []string{"", "/install", "/uninstall"} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("POST", "/api/v1/mcp"+p, nil))
		if w.Code != 401 {
			t.Fatal(p, w.Code)
		}
	}
	for i, p := range []string{"", "/install", "", "/uninstall", "", "/install", ""} {
		w := httptest.NewRecorder()
		c := endpoint.NewCall(w, nil)
		c.Request = httptest.NewRequest("POST", "/api/v1/mcp"+p, strings.NewReader("{}"))
		c.Request.Header.Set("x-token", "session")
		c.Request.Header.Set("Cookie", "secret")
		if p != "" {
			mcpManage(c)
		} else {
			mcpCall(c)
		}
		if w.Code != []int{503, 200, 200, 200, 503, 200, 200}[i] {
			t.Fatal(i, w.Code)
		}
		if p != "" && (w.Code != 200 || !strings.Contains(w.Body.String(), map[string]string{"/install": `"installed":true`, "/uninstall": `"installed":false`}[p])) {
			t.Fatal(w.Body.String())
		}
		if p == "" && w.Code != 503 && !strings.Contains(w.Body.String(), "jsonrpc") {
			t.Fatal(w.Code)
		}
	}
}

func TestMCPRoleBoundary(t *testing.T) {
	for _, role := range []string{"SUPER_ADMIN", "TENANT_ADMIN", "VIEWER", ""} {
		for _, suffix := range []string{"", "/install", "/uninstall", "/status"} {
			want := role == "SUPER_ADMIN" || role == "TENANT_ADMIN" && suffix == ""
			if mcpAllowed(role, "/api/v1/mcp"+suffix) != want {
				t.Errorf("role %q path %q", role, suffix)
			}
		}
	}
}
