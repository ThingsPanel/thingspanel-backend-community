package dal

import (
	"context"
	"errors"
	"project/internal/model"
	"project/pkg/global"
	"project/pkg/utils"
)

// SessionVersion reads the platform account, never the request or a cached role.
func SessionVersion(ctx context.Context, id, tenant, authority string) (int64, error) {
	if global.DB == nil || id == "" || authority == "" {
		return 0, errors.New("session unavailable")
	}
	var n int64
	err := global.DB.WithContext(ctx).Table("users").Select("auth_version").
		Where("id=? AND COALESCE(tenant_id,'')=? AND authority=? AND status='N'", id, tenant, authority).Row().Scan(&n)
	return n, err
}

// SessionCurrent protects bearer entry points which do not all use JWTAuth.
func SessionCurrent(ctx context.Context, c *utils.UserClaims) bool {
	if c == nil {
		return false
	}
	n, err := SessionVersion(ctx, c.ID, c.TenantID, c.Authority)
	if err != nil || n != c.AuthVersion {
		return false
	}
	if !c.Delegated {
		return c.ActorID == "" && c.ActorVersion == 0
	}
	if c.ActorID == "" {
		return false
	}
	var count int64
	err = global.DB.WithContext(ctx).Table("users").
		Where("id=? AND status='N' AND auth_version=? AND (authority='SYS_ADMIN' OR (authority='TENANT_ADMIN' AND tenant_id=? AND ?<>'SYS_ADMIN'))", c.ActorID, c.ActorVersion, c.TenantID, c.Authority).Count(&count).Error
	return err == nil && count == 1
}

// LoginAccount reads the password and revocation version from one database
// snapshot, so a concurrent password reset cannot upgrade an old credential.
func LoginAccount(ctx context.Context, email string) (*model.User, int64, error) {
	var row struct {
		model.User
		AuthVersion *int64
	}
	if global.DB == nil {
		return nil, 0, errors.New("login unavailable")
	}
	if err := global.DB.WithContext(ctx).Table("users").Where("email=?", email).First(&row).Error; err != nil {
		return nil, 0, err
	}
	if row.AuthVersion == nil {
		return nil, 0, errors.New("missing session version")
	}
	return &row.User, *row.AuthVersion, nil
}
