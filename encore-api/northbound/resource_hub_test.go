package northbound

import (
	"encore.app/internal/authz"
	"encore.app/l1-access/authn"
	"testing"
)

func TestResourceHubRoles(t *testing.T) {
	d := &authn.Data{UserID: "user", Roles: []string{"SYS_ADMIN"}}
	if _, err := checkPrincipal(d, true); err != nil || requireAction(d, authz.ActionView) != nil {
		t.Fatal("platform catalog denied")
	}
	if _, err := checkPrincipal(d, false); err == nil {
		t.Fatal("tenant required for configuration")
	}
	d.Roles[0] = "TENANT_ADMIN"
	if _, err := checkPrincipal(d, true); err == nil {
		t.Fatal("tenant required for tenant admin")
	}
	d.TenantID = "tenant"
	if requireAction(d, authz.ActionManage) != nil || d.Roles[0] != "TENANT_ADMIN" {
		t.Fatal("invalid tenant admin mapping")
	}
	d.Roles[0] = "TENANT_USER"
	if requireAction(d, authz.ActionManage) == nil {
		t.Fatal("viewer may not manage")
	}
}
