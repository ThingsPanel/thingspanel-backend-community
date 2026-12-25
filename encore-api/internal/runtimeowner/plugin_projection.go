package runtimeowner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"encore.app/internal/runtimeowner/model"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// PluginTarget contains routing data only. Neither the registration packet
// nor an HTTP credential belongs in the MQTT device projection.
type PluginTarget struct {
	ID, Name, Number, Protocol, Kind, Parent, Address, Event, Digest string
	Generation                                                       int64
	Timeout, Heartbeat                                               int
	ModelID, SnapshotID                                              string
	Revision                                                         int
	Replay                                                           bool
}

type pluginMarker struct {
	Owner      string `json:"nativePluginDeployment"`
	Generation int64  `json:"generation"`
	Event      string `json:"eventId"`
	Digest     string `json:"contentDigest"`
}

func projectedPlugin(tx *gorm.DB, tenant, deployment, id string) (model.Device, pluginMarker, error) {
	var d model.Device
	var m pluginMarker
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=?", id).Take(&d).Error
	if err != nil {
		return d, m, err
	}
	if d.TenantID != tenant || d.AdditionalInfo == nil || json.Unmarshal([]byte(*d.AdditionalInfo), &m) != nil || m.Owner != deployment || deployment == "" || d.ServiceAccessID != nil || d.DeviceConfigID == nil {
		return d, m, ErrNativeRegistrationConflict
	}
	return d, m, nil
}

// ApplyPluginTargets is called only after validating a complete plugin ACK.
// The gateway precedes its children and the complete route commits together.
func ApplyPluginTargets(ctx context.Context, db *gorm.DB, tenant, deployment string, targets []PluginTarget) error {
	if len(targets) == 0 || deployment == "" || tenant == "" {
		return ErrNativeRegistrationInvalid
	}
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		now := time.Now().UTC()
		for i, t := range targets {
			kind := map[string]string{"gateway": "2", "subdevice": "3", "standalone": "1"}[t.Kind]
			if kind == "" || t.Generation < 1 || t.Event == "" || t.Digest == "" || t.Number == "" || len(t.Number) > 36 ||
				(i == 0 && (kind == "3" || t.Parent != "")) ||
				(i > 0 && (kind != "3" || targets[0].Kind != "gateway" || t.Parent != targets[0].ID || t.Protocol != targets[0].Protocol || t.Address == "")) {
				return ErrNativeRegistrationInvalid
			}
			if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?,72311031))", t.ID).Error; err != nil {
				return err
			}
			d, old, err := projectedPlugin(tx, tenant, deployment, t.ID)
			fresh := errors.Is(err, gorm.ErrRecordNotFound)
			if err != nil && !fresh {
				return err
			}
			marker := pluginMarker{deployment, t.Generation, t.Event, t.Digest}
			if t.Replay && (fresh || old != marker || d.DeviceNumber != t.Number || d.Protocol == nil || *d.Protocol != t.Protocol ||
				(kind == "3" && (d.ParentID == nil || *d.ParentID != t.Parent || d.SubDeviceAddr == nil || *d.SubDeviceAddr != t.Address)) ||
				(kind != "3" && d.ParentID != nil)) {
				return ErrNativeRegistrationConflict
			}
			if !fresh {
				if old.Generation > t.Generation || (old.Generation == t.Generation && (old != marker || d.IsEnabled != "enabled" || d.ActivateFlag != "active")) {
					return ErrNativeRegistrationConflict
				}
				if old == marker {
					continue
				}
			} else {
				if err := tx.Create(&model.DeviceIDReservation{ID: t.ID, TenantID: tenant, State: "active", CreatedAt: now}).Error; err != nil {
					return err
				}
				voucher, _ := json.Marshal(map[string]string{"native_plugin_device": t.ID})
				d = model.Device{ID: t.ID, TenantID: tenant, CreatedAt: &now, Voucher: string(voucher)}
			}
			policy, _ := json.Marshal(map[string]int{"heartbeat": t.Heartbeat, "online_timeout": t.Timeout})
			other, access := string(policy), "A"
			configID := uuid.NewSHA1(uuid.NameSpaceOID, []byte("plugin/"+deployment+"/"+t.ID+"/"+fmt.Sprint(t.Generation))).String()
			c := model.DeviceConfig{ID: configID, TenantID: tenant, Name: "plugin-" + configID, DeviceType: kind, ProtocolType: &t.Protocol, OtherConfig: &other, DeviceConnType: &access, CreatedAt: now, UpdatedAt: now}
			if t.ModelID != "" {
				c.NativeThingModelID = &t.ModelID
				c.NativeThingModelSnapshotID = &t.SnapshotID
				c.NativeThingModelRevision = &t.Revision
				c.NativeBindingRevision = int(t.Generation)
			}
			if err := tx.Create(&c).Error; err != nil {
				return err
			}
			encoded, _ := json.Marshal(marker)
			info := string(encoded)
			d.AdditionalInfo = &info
			d.Name = &t.Name
			d.Protocol = &t.Protocol
			d.DeviceNumber = t.Number
			d.DeviceConfigID = &configID
			d.UpdateAt = &now
			d.ActivateAt = &now
			d.IsEnabled = "enabled"
			d.ActivateFlag = "active"
			d.AccessWay = &access
			d.ParentID = nil
			d.SubDeviceAddr = nil
			if kind == "3" {
				d.ParentID = &t.Parent
				d.SubDeviceAddr = &t.Address
			}
			if fresh {
				err = tx.Create(&d).Error
			} else {
				err = tx.Save(&d).Error
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
}

func DisablePluginTarget(ctx context.Context, db *gorm.DB, tenant, deployment, id string) error {
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?,72311031))", id).Error; err != nil {
			return err
		}
		_, _, err := projectedPlugin(tx, tenant, deployment, id)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		return tx.Model(&model.Device{}).Where("tenant_id=? AND (id=? OR parent_id=?) AND additional_info->>'nativePluginDeployment'=? AND service_access_id IS NULL", tenant, id, id, deployment).
			Updates(map[string]any{"is_enabled": "disabled", "is_online": 0}).Error
	})
}
