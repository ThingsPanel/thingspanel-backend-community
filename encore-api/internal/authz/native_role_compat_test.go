package authz

import (
	"encore.app/l1-access/authn"
	"testing"
)

func TestNativeOfficialRoleCompatibility(t *testing.T) {
	for _, resource := range []string{"template", "device", "group"} {
		for _, tc := range []struct {
			name  string
			roles []string
			want  bool
		}{
			{"verified tenant admin retains official authority", []string{"tenant_admin", "TENANT_ADMIN"}, true},
			{"lowercase role alone cannot gain native permission", []string{"tenant_admin"}, false},
			{"tenant user cannot gain administrator permission", []string{"tenant_viewer", "TENANT_USER"}, false},
		} {
			t.Run(resource+"/"+tc.name, func(t *testing.T) {
				if got := Can(&authn.Data{Roles: tc.roles}, resource, "read"); got != tc.want {
					t.Fatalf("got %v want %v", got, tc.want)
				}
			})
		}
	}
}
