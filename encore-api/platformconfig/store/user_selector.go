package store

import (
	"context"
	"database/sql"

	"encore.app/platformconfig/app"
	"gorm.io/gorm"
)

// Keep contact details in the protected delivery directory, outside the group picker.
type UserOption struct {
	ID   string `json:"user_id"`
	Name string `json:"name"`
}
type UserOptions struct {
	Total int64        `json:"total"`
	List  []UserOption `json:"list"`
}

func (s *LoginStore) UserSelector(ctx context.Context, tenant, name string, page, size int) (UserOptions, error) {
	var out UserOptions
	if tenant == "" {
		return out, app.ErrUnauthorized
	}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		q := tx.Table("users").Where("tenant_id = ? AND status = ? AND authority IN ?", tenant, "N", []string{"TENANT_ADMIN", "TENANT_USER"})
		if name != "" {
			q = q.Where("name LIKE ?", "%"+name+"%")
		}
		if err := q.Count(&out.Total).Error; err != nil {
			return err
		}
		return q.Select("id,name").Order("name,id").Limit(size).Offset((page - 1) * size).Find(&out.List).Error
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	return out, err
}
