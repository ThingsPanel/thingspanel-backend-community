package nodered

import (
	"crypto/sha256"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"project/pkg/utils"
)

func TestNodeRedNotificationScope(t *testing.T) {
	t.Setenv("TP_NODE_RED_TENANT_ID", "tenant")
	t.Setenv("TP_NODE_RED_NOTIFY_GROUPS", "group, group2")
	t.Setenv("TP_NODE_RED_NOTIFY_KEY_SHA256", fmt.Sprintf("%x", sha256.Sum256([]byte("demo"))))
	for _, tc := range []struct {
		tenant, key, group, subject string
		want                        int
	}{
		{"other", "demo", "group", "hello", 403},
		{"tenant", "other", "group", "hello", 403},
		{"tenant", "demo", "group3", "hello", 403},
		{"tenant", "demo", "group", " ", 400},
		{"tenant", "demo", "group2", "hello", 503},
	} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Set("claims", &utils.UserClaims{ID: "sender", TenantID: tc.tenant, Authority: "TENANT_ADMIN"})
		c.Request = httptest.NewRequest("POST", "/", strings.NewReader(fmt.Sprintf(`{"subject":%q,"text":"demo","eventId":"id","groupId":%q}`, tc.subject, tc.group)))
		c.Request.Header.Set("x-api-key", tc.key)
		Notify(c)
		if w.Code != tc.want {
			t.Errorf("%+v: got %d", tc, w.Code)
		}
	}
}

func TestNodeRedPolicyRestrictions(t *testing.T) {
	t.Setenv("TP_NODE_RED_MANAGED", "true")
	t.Setenv("TP_API_KEY_FILE", "/run/instance.key")
	t.Setenv("TP_NODE_RED_NOTIFY_KEY_SHA256", "")
	t.Setenv("TP_NODE_RED_NOTIFY_GROUPS", "")
	if !allowedPolicy("a") {
		t.Fatal("managed instance needs no manual group")
	}
	t.Setenv("TP_NODE_RED_NOTIFY_GROUPS", "a, b")
	if !allowedPolicy("b") || allowedPolicy("c") {
		t.Fatal("explicit scope must still apply")
	}
	t.Setenv("TP_NODE_RED_NOTIFY_GROUPS", "")
	t.Setenv("TP_NODE_RED_MANAGED", "false")
	if allowedPolicy("a") {
		t.Fatal("external instance must not inherit managed grants")
	}
}
