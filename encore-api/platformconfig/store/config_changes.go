package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"encore.app/platformconfig/app"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var ErrConfigChanged = errors.New("configuration changed")
var ErrConfigReferenced = errors.New("configuration referenced")

func (c RegisteredConfig) Version() string {
	raw, _ := json.Marshal(c)
	return fmt.Sprintf(`"config-%x"`, sha256.Sum256(raw))
}

type ConfigurationBinding struct {
	ExpectedRevision  *int64 `json:"expectedRevision"`
	Clear             bool   `json:"clear"`
	ModelID           string `json:"modelId"`
	SnapshotID        string `json:"snapshotId"`
	PublishedRevision uint64 `json:"publishedRevision"`
}

type ConfigLabels struct {
	ModelBinding *ConfigurationBinding `json:"modelBinding"`
	Name         *string               `json:"name"`
	Description  *string               `json:"description"`
	Remark       *string               `json:"remark"`
}

// A nil change requests deletion. Only free-standing configurations may be
// deleted. In particular do not rely on cascading script deletion or on the
// market import table having a foreign key.
func (s *LoginStore) ChangeConfig(ctx context.Context, tenant, id, version string, change *ConfigLabels) (RegisteredConfig, error) {
	var out RegisteredConfig
	if tenant == "" || id == "" {
		return out, app.ErrUnauthorized
	}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		scope := func() *gorm.DB { return tx.Table("device_configs").Where("tenant_id=? AND id=?", tenant, id) }
		err := scope().Select(configFields).Clauses(clause.Locking{Strength: "UPDATE"}).Take(&out).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return sql.ErrNoRows
		}
		if err != nil {
			return err
		}
		if out.Version() != version {
			return ErrConfigChanged
		}
		if change == nil || change.Name != nil || change.ModelBinding != nil {
			var count int64
			if err := tx.Table("market_native_model_imports").Where("local_device_config_id=?", id).Count(&count).Error; err != nil {
				return err
			}
			if count > 0 {
				return ErrConfigReferenced
			}
		}
		if change == nil {
			for _, table := range []string{"devices", "products", "data_scripts"} {
				var count int64
				if err := tx.Table(table).Where("device_config_id=?", id).Count(&count).Error; err != nil {
					return err
				}
				if count > 0 {
					return ErrConfigReferenced
				}
			}
			res := scope().Delete(&RegisteredConfig{})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected != 1 {
				return ErrConfigChanged
			}
			return nil
		}
		updates := map[string]any{"updated_at": time.Now().UTC()}
		if change.Name != nil {
			updates["name"] = *change.Name
		}
		if change.Description != nil {
			updates["description"] = *change.Description
		}
		if change.Remark != nil {
			updates["remark"] = *change.Remark
		}
		query := scope()
		if binding := change.ModelBinding; binding != nil {
			if binding.ExpectedRevision == nil {
				return ErrConfigChanged
			}
			query = query.Where("native_binding_revision = ?", *binding.ExpectedRevision)
			updates["native_binding_revision"] = gorm.Expr("native_binding_revision + 1")
			if binding.Clear {
				updates["native_thing_model_id"] = nil
				updates["native_thing_model_snapshot_id"] = nil
				updates["native_thing_model_revision"] = nil
			} else {
				updates["device_template_id"] = nil
				updates["native_thing_model_id"] = binding.ModelID
				updates["native_thing_model_snapshot_id"] = binding.SnapshotID
				updates["native_thing_model_revision"] = binding.PublishedRevision
			}
		}
		res := query.Updates(updates)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrConfigChanged
		}
		return scope().Select(configFields).Take(&out).Error
	})
	return out, err
}
