package store

import (
	"context"
	"database/sql"
	"errors"
	"sort"

	"encore.app/platformconfig/app"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var ErrConfigRole = errors.New("incompatible configuration role")

type ConfigurableDevice struct {
	ID             string  `json:"id"`
	Name           *string `json:"name"`
	DeviceConfigID *string `json:"configurationId"`
	ConfigName     *string `json:"configurationName"`
}

func (s *LoginStore) ConfigurableDevices(ctx context.Context, tenant, group, search, scope string, page, size int) ([]ConfigurableDevice, error) {
	if tenant == "" || page < 1 || size < 1 || size > 200 {
		return nil, app.ErrUnauthorized
	}
	items := []ConfigurableDevice{}
	q := s.db.WithContext(ctx).Table("devices AS d").Select("d.id,d.name,NULLIF(d.device_config_id,'') AS device_config_id,c.name AS config_name").
		Joins("LEFT JOIN device_configs AS c ON c.id=NULLIF(d.device_config_id,'') AND c.tenant_id=d.tenant_id").
		Where("d.tenant_id=? AND d.activate_flag=? AND (NULLIF(d.device_config_id,'') IS NULL OR c.id IS NOT NULL)", tenant, "active")
	if group != "" {
		q = q.Where("EXISTS (SELECT 1 FROM r_group_device AS m WHERE m.group_id=? AND m.device_id=d.id AND m.tenant_id=d.tenant_id)", group)
	}
	if search != "" {
		q = q.Where("d.name LIKE ?", "%"+search+"%")
	}
	if scope == "bound" {
		q = q.Where("c.id IS NOT NULL")
	}
	if scope == "unbound" {
		q = q.Where("c.id IS NULL")
	}
	err := q.Order("d.created_at DESC,d.id").Offset((page - 1) * size).Limit(size).Scan(&items).Error
	return items, err
}

// Assign unconfigured historical records only. Lock devices in the same order
// as the original configuration writer before acquiring the shared config lock.
func (s *LoginStore) AssignConfig(ctx context.Context, tenant, id string, ids []string) error {
	if tenant == "" || id == "" || len(ids) == 0 || len(ids) > 100 {
		return app.ErrUnauthorized
	}
	ordered := append([]string(nil), ids...)
	sort.Strings(ordered)
	return s.assignmentTransaction(ctx, func(tx *gorm.DB) error {
		var devices []struct {
			ID                       string
			ParentID, DeviceConfigID *string
		}
		err := tx.Table("devices").Select("id,parent_id,device_config_id").Where("tenant_id=? AND id IN ?", tenant, ordered).Order("id").Clauses(clause.Locking{Strength: "UPDATE"}).Find(&devices).Error
		if err != nil {
			return err
		}
		if len(devices) != len(ordered) {
			return sql.ErrNoRows
		}
		var cfg struct{ DeviceType string }
		err = tx.Table("device_configs").Select("device_type").Where("tenant_id=? AND id=?", tenant, id).Clauses(clause.Locking{Strength: "SHARE"}).Take(&cfg).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return sql.ErrNoRows
		}
		if err != nil {
			return err
		}
		if cfg.DeviceType != "1" && cfg.DeviceType != "2" && cfg.DeviceType != "3" {
			return ErrConfigRole
		}
		for _, d := range devices {
			if d.DeviceConfigID != nil && *d.DeviceConfigID != "" {
				return ErrConfigChanged
			}
			if d.ParentID != nil && *d.ParentID != "" && cfg.DeviceType == "1" {
				return ErrConfigRole
			}
		}
		if cfg.DeviceType != "2" {
			var count int64
			if err = tx.Table("devices").Where("parent_id IN ?", ordered).Count(&count).Error; err != nil {
				return err
			}
			if count > 0 {
				return ErrConfigRole
			}
		}
		res := tx.Table("devices").Where("tenant_id=? AND id IN ? AND (device_config_id IS NULL OR device_config_id='')", tenant, ordered).Update("device_config_id", id)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != int64(len(ordered)) {
			return ErrConfigChanged
		}
		return nil
	})
}

var ErrAssignmentUnknown = errors.New("device configuration assignment outcome unknown")

// A lost acknowledgement must not be reported as a normal role conflict or a
// safe retry. GORM's Transaction helper discards rollback errors.
func (s *LoginStore) assignmentTransaction(ctx context.Context, apply func(*gorm.DB) error) (result error) {
	tx := s.db.WithContext(ctx).Begin()
	if tx.Error != nil {
		return tx.Error
	}
	settled := false
	defer func() {
		if !settled {
			if err := tx.Rollback().Error; err != nil {
				result = errors.Join(ErrAssignmentUnknown, result, err)
			}
		}
	}()
	if err := apply(tx); err != nil {
		return err
	}
	err := tx.Commit().Error
	settled = true
	if err != nil {
		return errors.Join(ErrAssignmentUnknown, err)
	}
	return nil
}
