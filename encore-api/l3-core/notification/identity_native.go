package notification

import (
	"context"
	"encore.app/internal/authcore"
)

type nativeSessionChecker struct{}

func (nativeSessionChecker) CheckUserSession(ctx context.Context, raw string) (UserPrincipal, error) {
	runtime, e := authcore.Load()
	if e != nil {
		return UserPrincipal{}, ErrIdentityUnauthorized
	}
	u, e := runtime.Core.Check(ctx, raw)
	if e != nil || u.Delegated {
		return UserPrincipal{}, ErrIdentityUnauthorized
	}
	return UserPrincipal{UserID: u.ID, TenantID: u.TenantID, Roles: []string{u.Authority}, Scopes: scopesForAuthority(u.Authority)}, nil
}
