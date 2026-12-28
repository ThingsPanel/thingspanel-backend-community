package authn

import (
	"context"
	"encore.app/internal/authcore"
	"encore.dev/beta/errs"
	"testing"
)

func TestRejectAmbiguousOrMissingCredentials(t *testing.T) {
	for _, params := range []*AuthParams{nil, {}, {Authorization: "Basic invalid"}, {Authorization: "Bearer a", Token: "b"}} {
		if id, data, err := AuthHandler(context.Background(), params); id != "" || data != nil || err.(*errs.Error).Code != errs.Unauthenticated {
			t.Fatal("accepted invalid credentials")
		}
	}
}
func TestNoAuthenticationBypass(t *testing.T) {
	for _, mode := range []string{"legacy-jwt", "dev", "passthrough", ""} {
		t.Setenv("TP_AUTH_MODE", mode)
		if id, data, err := AuthHandler(context.Background(), &AuthParams{Token: "tenant_admin"}); id != "" || data != nil || err == nil {
			t.Fatalf("identity issued in %q", mode)
		}
	}
}
func TestNativeRoleBoundaries(t *testing.T) {
	for authority, role := range map[string]string{"SYS_ADMIN": "platform_admin", "TENANT_ADMIN": "tenant_admin", "TENANT_USER": "tenant_viewer"} {
		roles, err := verifiedNativeRoles(authority)
		if err != nil || len(roles) != 2 || roles[0] != role || roles[1] != authority {
			t.Fatalf("bad roles: %v", roles)
		}
		data := nativeIdentityData(authcore.User{ID: "u", Authority: authority}, roles)
		if data.TenantID != "" || len(data.Scopes) != 0 {
			t.Fatalf("unexpected scope: %v", data)
		}
	}
	if _, err := verifiedNativeRoles("unknown"); err == nil {
		t.Fatal("unknown authority accepted")
	}
}
