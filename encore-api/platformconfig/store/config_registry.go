package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"encore.app/platformconfig/app"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Device configurations are foreign-key targets for imported devices. They
// are not native access templates. Keep protocol JSON and secrets write-only.
type ConfigRegistration struct {
	Name             string  `json:"name"`
	DeviceType       string  `json:"deviceType"`
	DeviceTemplateID *string `json:"deviceTemplateId"`
	ProtocolType     string  `json:"protocolType"`
	VoucherType      string  `json:"voucherType"`
	DeviceConnType   string  `json:"deviceConnType"`
	Description      *string `json:"description"`
	Remark           *string `json:"remark"`
}

type RegisteredConfig struct {
	ID                 string `json:"id"`
	ConfigRegistration `gorm:"embedded"`
	CreatedAt          time.Time `json:"createdAt"`
	UpdatedAt          time.Time `json:"updatedAt"`
}

const configFields = "id,name,device_type,device_template_id,protocol_type,voucher_type,device_conn_type,description,remark,created_at,updated_at"

func (s *LoginStore) RegisteredConfig(ctx context.Context, tenant, id string) (RegisteredConfig, error) {
	var out RegisteredConfig
	if tenant == "" || id == "" {
		return out, app.ErrUnauthorized
	}
	err := s.db.WithContext(ctx).Table("device_configs").Select(configFields).Where("tenant_id=? AND id=?", tenant, id).Take(&out).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		err = sql.ErrNoRows
	}
	return out, err
}

type ConfigPage struct {
	Items []DeviceConfigOption `json:"items"`
	Total int64                `json:"total"`
}
type ConfigFilter struct {
	Search, Kind, Protocol, Template string
	Page, Size                       int
}

func (s *LoginStore) RegisteredConfigs(ctx context.Context, tenant string, f ConfigFilter) (ConfigPage, error) {
	out := ConfigPage{Items: []DeviceConfigOption{}}
	if tenant == "" || f.Page < 1 || f.Size < 1 || f.Size > 200 {
		return out, app.ErrUnauthorized
	}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		q := tx.Table("device_configs").Where("tenant_id=?", tenant)
		if f.Search != "" {
			q = q.Where("name LIKE ?", "%"+f.Search+"%")
		}
		if f.Kind != "" {
			q = q.Where("device_type=?", f.Kind)
		}
		if f.Protocol != "" {
			q = q.Where("protocol_type=?", f.Protocol)
		}
		if f.Template != "" {
			q = q.Where("device_template_id=?", f.Template)
		}
		if err := q.Count(&out.Total).Error; err != nil {
			return err
		}
		return q.Select("id,name").Order("created_at DESC,id").Offset((f.Page - 1) * f.Size).Limit(f.Size).Find(&out.Items).Error
	}, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	return out, err
}

func (s *LoginStore) RegisterConfig(ctx context.Context, tenant string, in ConfigRegistration, protocol, additional *string) (RegisteredConfig, error) {
	var out RegisteredConfig
	if tenant == "" {
		return out, app.ErrUnauthorized
	}
	id := uuid.NewString()
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if in.DeviceTemplateID != nil {
			var row struct{ ID string }
			err := tx.Table("device_templates").Select("id").Clauses(clause.Locking{Strength: "SHARE"}).Where("tenant_id=? AND id=?", tenant, *in.DeviceTemplateID).Take(&row).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return sql.ErrNoRows
			}
			if err != nil {
				return err
			}
		}
		now := time.Now().UTC()
		values := map[string]any{"id": id, "tenant_id": tenant, "name": in.Name, "device_type": in.DeviceType, "device_template_id": in.DeviceTemplateID, "protocol_type": in.ProtocolType, "voucher_type": in.VoucherType, "device_conn_type": in.DeviceConnType, "description": in.Description, "remark": in.Remark, "protocol_config": protocol, "additional_info": additional, "created_at": now, "updated_at": now, "template_secret": uuid.NewString(), "auto_register": 0}
		if err := tx.Table("device_configs").Clauses(clause.Returning{Columns: []clause.Column{{Name: "id"}}}).Create(values).Error; err != nil {
			return err
		}
		return tx.Table("device_configs").Select(configFields).Where("tenant_id=? AND id=?", tenant, id).Take(&out).Error
	})
	return out, err
}
