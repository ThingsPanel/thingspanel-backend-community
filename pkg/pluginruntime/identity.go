// Package pluginruntime exposes the existing identity owner to native services.
package pluginruntime

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
	"project/internal/pluginidentity"
)

type Identity = pluginidentity.Identity

// Authenticate restricts protocol reads to the installed shared instance.
// Possession of a tenant-issued token never confers platform-wide access.
func Authenticate(ctx context.Context, db *gorm.DB, token string) (*Identity, error) {
	db = db.WithContext(ctx)
	id, err := pluginidentity.NewStore(func() *gorm.DB { return db }).Authenticate(token, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	if id.TenantID != "" || !((id.PluginInstance == "modbus" && id.ServiceIdentifier == "MODBUS") ||
		(id.PluginInstance == "http-adapter" && id.ServiceIdentifier == "HTTP")) {
		return nil, pluginidentity.ErrDenied
	}
	var n int64
	err = db.Table("plugin_installations").Where("tenant_id = ? AND plugin_id = ? AND generation = ? AND desired = ? AND state = ?",
		"", id.PluginInstance, id.Generation, "enabled", "enabled").Count(&n).Error
	if err != nil {
		return nil, err
	}
	if n != 1 {
		return nil, pluginidentity.ErrDenied
	}
	return id, nil
}

func Denied(err error) bool { return errors.Is(err, pluginidentity.ErrDenied) }
