package store

import (
	"context"
	"database/sql"
	"errors"

	"encore.app/platformconfig/app"
	"gorm.io/gorm"
)

// The lookup key is device_configs.id. DeviceTemplateID refers to a different
// object. Only return the fields needed by the model viewer and device editor.
type DeviceConfigModel struct {
	ID                         string  `json:"id"`
	DeviceTemplateID           *string `json:"device_template_id"`
	NativeThingModelID         *string `json:"native_thing_model_id"`
	NativeThingModelSnapshotID *string `json:"native_thing_model_snapshot_id"`
	NativeThingModelRevision   *int64  `json:"native_thing_model_revision"`
	NativeBindingRevision      int64   `json:"native_binding_revision"`
	AdditionalInfo             *string `json:"additional_info"`
}

func (s *LoginStore) DeviceConfigModel(ctx context.Context, tenant, id string) (DeviceConfigModel, error) {
	var out DeviceConfigModel
	if tenant == "" || id == "" {
		return out, app.ErrUnauthorized
	}
	err := s.db.WithContext(ctx).Table("device_configs").Select("id,device_template_id,native_thing_model_id,native_thing_model_snapshot_id,native_thing_model_revision,native_binding_revision,additional_info").Where("tenant_id = ? AND id = ?", tenant, id).Take(&out).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return out, sql.ErrNoRows
	}
	return out, err
}
