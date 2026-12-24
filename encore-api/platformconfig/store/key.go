package store

import (
	"context"
	"errors"
	"strings"

	"encore.app/platformconfig/app"
	"gorm.io/gorm"
)

// KeyPrincipal reads the same primary as the adopted dictionary. A key cannot
// inherit its creator's platform administrator privileges. The current policy
// owner separately verifies the account and exact resource on every operation.
func (s *LoginStore) KeyPrincipal(ctx context.Context, key string) (app.Principal, error) {
	if key == "" || len(key) > 1024 || strings.TrimSpace(key) != key || strings.ContainsAny(key, ",\x00") {
		return app.Principal{}, app.ErrUnauthorized
	}
	if s == nil || s.db == nil {
		return app.Principal{}, app.ErrUnavailable
	}
	var row struct{ CreatedID, TenantID string }
	err := s.db.WithContext(ctx).Table("open_api_keys AS k").
		Select("k.created_id, k.tenant_id").
		Joins("JOIN users AS u ON u.id=k.created_id AND u.tenant_id=k.tenant_id").
		Where("k.api_key = ? AND k.status = 1 AND u.status = 'N' AND k.tenant_id <> ''", key).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return app.Principal{}, app.ErrUnauthorized
	}
	if err != nil {
		return app.Principal{}, app.ErrUnavailable
	}
	p := app.Principal{SubjectID: row.CreatedID, TenantID: row.TenantID}
	if !app.CompleteIdentity(p) {
		return app.Principal{}, app.ErrUnauthorized
	}
	return p, nil
}
