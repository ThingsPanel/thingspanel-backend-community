package store

import (
	"context"
	"encore.app/platformconfig/app"
)

// Connector imports refer to device_configs.id. A template ID would violate
// the device configuration foreign key.
type DeviceConfigOption struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (s *LoginStore) DeviceConfigMenu(ctx context.Context, tenant, name, kind, protocol string) ([]DeviceConfigOption, error) {
	if tenant == "" {
		return nil, app.ErrUnauthorized
	}
	q := s.db.WithContext(ctx).Table("device_configs").Select("id,name").Where("tenant_id = ?", tenant)
	if name != "" {
		q = q.Where("name LIKE ?", "%"+name+"%")
	}
	if kind != "" {
		q = q.Where("device_type = ?", kind)
	}
	if protocol != "" {
		q = q.Where("protocol_type = ?", protocol)
	}
	options := make([]DeviceConfigOption, 0)
	err := q.Order("created_at DESC,id").Find(&options).Error
	return options, err
}
