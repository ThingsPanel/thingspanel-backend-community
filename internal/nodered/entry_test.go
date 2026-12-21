package nodered

import (
	"encoding/json"
	"github.com/gin-gonic/gin"
	"net/http/httptest"
	"project/pkg/utils"
	"strings"
	"testing"
)

func TestEntry(t *testing.T) {
	t.Setenv("TP_NODE_RED_TENANT_ID", "a")
	t.Setenv("TP_NODE_RED_STATE_DIR", t.TempDir())
	const editor = "http://127.0.0.1:1880"
	t.Setenv("TP_NODE_RED_EDITOR_URL", editor)
	claims := utils.UserClaims{ID: "u", Authority: "TENANT_ADMIN", TenantID: "a"}
	check := func(body string, code int, state string) {
		t.Helper()
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		method := "GET"
		if body != "" {
			method = "PUT"
		}
		c.Request = httptest.NewRequest(method, "/", strings.NewReader(body))
		c.Set("claims", &claims)
		Entry(c)
		var resp struct{ Data View }
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil || w.Code != code || resp.Data.State != state || resp.Data.CanOpen != (state == "enabled") || (resp.Data.EditorURL != "") != (state == "enabled") {
			t.Fatalf("%d %s", w.Code, w.Body.String())
		}
	}
	const on = `{"enabled":true}`
	check("", 200, "disabled")
	for _, bad := range []string{`{}`, `{"enabled":"true"}`, `{"enabled":true,"tenantId":"b"}`, on + on} {
		check(bad, 400, "")
	}
	check(on, 200, "enabled")
	check(on, 200, "enabled")
	check("", 200, "enabled")
	claims.TenantID = "b"
	check("", 200, "uninstalled")
	check(on, 403, "")
	claims.TenantID = "a"
	claims.Delegated = true
	check("", 200, "uninstalled")
	check(on, 403, "")
	claims.Delegated = false
	claims.Authority = "TENANT_USER"
	check("", 200, "uninstalled")
	check(on, 403, "")
	claims.Authority = "TENANT_ADMIN"
	t.Setenv("TP_NODE_RED_EDITOR_URL", "https://another.example.org")
	check("", 200, "disabled")
	for _, bad := range []string{"javascript:alert(1)", "http://remote.local", "https://user:pass@host", "https://host/?token=x", "https://host/#secret"} {
		t.Setenv("TP_NODE_RED_EDITOR_URL", bad)
		check("", 200, "failed")
		check(on, 503, "")
	}
	t.Setenv("TP_NODE_RED_EDITOR_URL", editor)
	check("", 200, "enabled")
	check(`{"enabled":false}`, 200, "disabled")
	check("", 200, "disabled")
}
