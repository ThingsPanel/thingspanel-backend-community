package dal

import (
	"context"
	"errors"
	"project/pkg/global"
	"project/pkg/utils"
)

// The community API checks the current account in the shared platform schema.
func NativeAccountCurrent(ctx context.Context, claims *utils.UserClaims) bool {
	current, err := nativeAccountCurrent(ctx, claims)
	return err == nil && current
}

func nativeAccountCurrent(ctx context.Context, claims *utils.UserClaims) (bool, error) {
	var count int64
	if claims == nil || global.DB == nil {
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
