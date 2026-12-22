package authn

import "testing"

func TestVerifiedNativeRoles(t *testing.T) {
	for authority, mapped := range map[string]string{"SYS_ADMIN": "platform_admin", "TENANT_ADMIN": "tenant_admin", "TENANT_USER": "tenant_viewer"} {
		roles, err := verifiedNativeRoles(authority)
		if err != nil || len(roles) != 2 || roles[0] != mapped || roles[1] != authority {
			t.Fatalf("%s: %v %v", authority, roles, err)
		}
	}
	for _, invalid := range []string{"tenant_admin", "platform_admin", "tenant_viewer", " TENANT_ADMIN", "TENANT_ADMIN ", "UNKNOWN", ""} {
		if roles, err := verifiedNativeRoles(invalid); err == nil || roles != nil {
			t.Fatalf("invalid authority accepted %q", invalid)
		}
	}
}
