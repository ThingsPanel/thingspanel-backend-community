package authn

import (
	"context"
	"encore.app/internal/authcore"
	"encore.dev/beta/auth"
	"encore.dev/beta/errs"
	"errors"
	"strings"
)

// Data is injected into request context by Encore auth handler.
// It is used by service-level authorization checks.
type Data struct {
	Delegated           bool     `json:"delegated,omitempty"`
	UserID              string   `json:"user_id"`
	TenantID            string   `json:"tenant_id"`
	Roles               []string `json:"roles"`
	Scopes              []string `json:"scopes"`
	AuthorizedDeviceIDs []string `json:"authorized_device_ids"`
}

type AuthParams struct {
	Authorization string `header:"Authorization"`
	Token         string `header:"x-token"`
}

//encore:authhandler
func AuthHandler(ctx context.Context, params *AuthParams) (auth.UID, *Data, error) {
	if params == nil {
		return "", nil, &errs.Error{Code: errs.Unauthenticated, Message: "missing token"}
	}
	token := strings.TrimSpace(params.Authorization)
	if token != "" {
		if !strings.HasPrefix(token, "Bearer ") {
			return "", nil, &errs.Error{Code: errs.Unauthenticated, Message: "invalid authorization"}
		}
		token = strings.TrimPrefix(token, "Bearer ")
	}
	if token != "" && params.Token != "" && token != params.Token {
		return "", nil, &errs.Error{Code: errs.Unauthenticated, Message: "conflicting credentials"}
	}
	if token == "" {
		token = params.Token
	}
	return authenticate(ctx, token)
}
func authenticate(ctx context.Context, token string) (auth.UID, *Data, error) {
	t := strings.TrimSpace(token)
	if t == "" {
		return "", nil, &errs.Error{Code: errs.Unauthenticated, Message: "missing token"}
	}

	runtime, e := authcore.Load()
	if e != nil {
		return "", nil, &errs.Error{Code: errs.Unavailable, Message: "authentication unavailable"}
	}
	u, e := runtime.Core.Check(ctx, t)
	if e != nil {
		code := errs.Unauthenticated
		if errors.Is(e, authcore.ErrUnavailable) {
			code = errs.Unavailable
		}
		return "", nil, &errs.Error{Code: code, Message: "session unavailable"}
	}
	roles, e := verifiedNativeRoles(u.Authority)
	if e != nil {
		return "", nil, &errs.Error{Code: errs.Unauthenticated, Message: "invalid role"}
	}
	return auth.UID(u.ID), nativeIdentityData(u, roles), nil
}

// CurrentData returns only a principal authenticated by Encore.
func CurrentData() *Data {
	data, _ := auth.Data().(*Data)
	return data
}

// Called only after live account/session validation; retain exact official role.
func verifiedNativeRoles(authority string) ([]string, error) {
	role, err := authcore.Role(authority)
	if err != nil {
		return nil, err
	}
	return []string{role, authority}, nil
}

func nativeIdentityData(u authcore.User, roles []string) *Data {
	return &Data{UserID: u.ID, TenantID: u.TenantID, Roles: roles, Delegated: u.Delegated}
}
