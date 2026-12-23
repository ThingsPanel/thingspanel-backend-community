package api

import (
	"net/http/httptest"
	"testing"

	"project/pkg/utils"

	"github.com/gin-gonic/gin"
)

func TestSystemHealthStatusRoles(t *testing.T) {
	for _, tc := range []struct {
		role               string
		delegated, allowed bool
	}{
		{"", false, false}, {"TENANT_ADMIN", false, false}, {"TENANT_USER", false, false}, {"SYS_ADMIN", true, false}, {"SYS_ADMIN", false, true},
	} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		if tc.role != "" {
			c.Set("claims", &utils.UserClaims{Authority: tc.role, Delegated: tc.delegated})
		}
		SystemHealthStatus(c)
		_, ok := c.Get("data")
		if ok != tc.allowed || (!ok && w.Code != 403) || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("role=%+v status=%d data=%v", tc, w.Code, ok)
		}
	}
}
