package middleware

import (
	"context"
	"errors"
	"net/http"
	"os"
	"project/pkg/global"
	"project/pkg/utils"

	"project/pkg/endpoint"
)

// RetireAuthWriters is installed before all routes during the explicit cutover.
// It refuses direct access to old writers instead of proxying credentials.
func RetireAuthWriters() endpoint.Handler {
	return func(c *endpoint.Call) {
		if os.Getenv("TP_AUTH_OWNER") != "encore" {
			c.Next()
			return
		}
		switch c.Request.URL.Path {
		case "/api/v1/login", "/api/v1/user/refresh", "/api/v1/user/transform",
			"/api/v1/tenant/email/register", "/api/v1/tenant/super-admin/init", "/api/v1/tenant/market-register":
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, map[string]any{"code": 503, "message": "authentication route has moved"})
			return
		}
		c.Next()
	}
}

// The community API checks the current account in the shared platform schema.
func NativeAccountCurrent(ctx context.Context, claims *utils.UserClaims) bool {
	if os.Getenv("TP_AUTH_OWNER") != "encore" {
		return true
	}
	current, err := nativeAccountCurrent(ctx, claims)
	return err == nil && current
}

func nativeAccountCurrent(ctx context.Context, claims *utils.UserClaims) (bool, error) {
	var count int64
	if global.DB == nil {
		return false, errors.New("account database unavailable")
	}
	e := global.DB.WithContext(ctx).Table("users").Where("id = ? AND status = 'N' AND auth_version = ? AND authority = ? AND COALESCE(tenant_id,'') = ?", claims.ID, claims.AuthVersion, claims.Authority, claims.TenantID).Count(&count).Error
	if e != nil || count != 1 {
		return false, e
	}
	if claims.Delegated {
		if claims.ActorID == "" {
			return false, nil
		}
		e = global.DB.WithContext(ctx).Table("users").Where("id=? AND status='N' AND auth_version=? AND (authority='SYS_ADMIN' OR (authority='TENANT_ADMIN' AND tenant_id=? AND ? <> 'SYS_ADMIN'))", claims.ActorID, claims.ActorVersion, claims.TenantID, claims.Authority).Count(&count).Error
	}
	return count == 1, e
}
