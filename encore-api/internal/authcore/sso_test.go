package authcore

import "testing"

func TestSSOIdentity(t *testing.T) {
	u := User{ID: "account", Status: "N", Email: "a@example.org", Authority: "SYS_ADMIN"}
	for _, tc := range []struct{ authority, tenant, role, space string }{
		{"SYS_ADMIN", "", "SUPER_ADMIN", "thingspanel-sys-admin"},
		{"TENANT_ADMIN", "short", "TENANT_ADMIN", "short"},
		{"TENANT_USER", "short", "VIEWER", "short"},
	} {
		u.Authority, u.TenantID = tc.authority, tc.tenant
		data, err := ssoIdentity(u)
		if err != nil || data["role"] != tc.role || data["tenantId"] != tc.space || len(data) != 5 {
			t.Fatal(tc, err)
		}
	}
	for _, change := range []func(*User){func(v *User) { v.Delegated = true }, func(v *User) { v.TenantID = "" }, func(v *User) { v.Status = "D" }, func(v *User) { v.Email = "Name <a@example.org>" }, func(v *User) { v.Authority = "unknown" }} {
		v := u
		change(&v)
		if _, err := ssoIdentity(v); err != ErrUnauthorized {
			t.Fatal("invalid SSO identity accepted")
		}
	}
}
