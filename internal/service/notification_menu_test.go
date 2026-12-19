package service

import (
	"project/pkg/utils"
	"testing"
)

func TestNotificationMenuScope(t *testing.T) {
	for _, c := range []struct{ tenant, role, want string }{
		{"a", "TENANT_ADMIN", "tenant"}, {"b", "SYS_ADMIN", "platform"}, {"a", "TENANT_USER", ""}, {"aa", "TENANT_ADMIN", ""}, {"", "SYS_ADMIN", "platform"},
	} {
		u := &utils.UserClaims{TenantID: c.tenant, Authority: c.role}
		if got := notificationMenuScope(u, "a, b,"); got != c.want || notificationMenuScope(u, "") != "" {
			t.Errorf("%+v got %q", c, got)
		}
	}
}

func TestNotificationMenuDefaultScope(t *testing.T) {
	for _, tc := range []struct{ tenant, role, want string }{
		{"", "SYS_ADMIN", "platform"}, {"", "TENANT_ADMIN", ""}, {"tenant", "TENANT_ADMIN", "tenant"}, {"tenant", "TENANT_USER", ""},
	} {
		if got := notificationMenuScope(&utils.UserClaims{TenantID: tc.tenant, Authority: tc.role}, "*"); got != tc.want {
			t.Errorf("%+v got %q", tc, got)
		}
	}
}
