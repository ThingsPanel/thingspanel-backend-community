package runtimeowner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"encore.app/internal/runtimeowner/model"
	"strings"
)

type NativeRuntimeLifecycle struct {
	RuntimeConfiguration *NativeRuntimeConfiguration `json:"runtimeConfiguration,omitempty"`
	EventID              string                      `json:"eventId"`
	DeviceID             string                      `json:"deviceId"`
	Generation           int64                       `json:"generation"`
	Kind                 string                      `json:"kind"`
	DeviceNumber         string                      `json:"deviceNumber"`
	State                string                      `json:"state,omitempty"`
}
type nativeLifecycleEvent struct {
	EventID       string `gorm:"primaryKey"`
	DeviceID      string
	RequestSHA256 string `gorm:"column:request_sha256"`
	Generation    int64
	Applied       bool
}

func (nativeLifecycleEvent) TableName() string { return "native_runtime_lifecycle_events" }

// ApplyNativeRuntimeLifecycle changes only a projection owned by this deployment.
// Deletion commits credential invalidation first; retries finish only after all
// old broker leases are acknowledged or expire. The identity tombstone remains.
func ApplyNativeRuntimeLifecycle(ctx context.Context, db *gorm.DB, tenant, deployment string, in NativeRuntimeLifecycle) error {
	validID := func(s string) bool { u, e := uuid.Parse(s); return e == nil && u != uuid.Nil && u.String() == s }
	if !validID(in.EventID) || !validID(in.DeviceID) || !validID(tenant) || deployment == "" || in.Generation < 1 || (in.Kind != "device_renumber" && in.Kind != "device_deletion" && in.Kind != "administrative_state" && in.Kind != "template_binding") {
		return ErrNativeRegistrationInvalid
	}
	if in.Kind == "template_binding" {
		return applyNativeRuntimeConfiguration(ctx, db, tenant, deployment, in)
	}
	if in.Kind == "device_renumber" && (in.DeviceNumber == "" || len(in.DeviceNumber) > 36 || strings.TrimSpace(in.DeviceNumber) != in.DeviceNumber) {
		return ErrNativeRegistrationInvalid
	}
	if in.Kind == "administrative_state" && in.State != "enabled" && in.State != "disabled" {
		return ErrNativeRegistrationInvalid
	}
	raw, _ := json.Marshal(in)
	sum := sha256.Sum256(raw)
	digest := hex.EncodeToString(sum[:])
	alreadyApplied := false
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 72311031))", in.DeviceID).Error; err != nil {
			return err
		}
		var owner nativeRuntimeRegistration
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("device_id=?", in.DeviceID).Take(&owner).Error; err != nil {
			return ErrNativeRegistrationConflict
		}
		if owner.NativeTenantID != tenant || owner.DeploymentID != deployment {
			return ErrNativeRegistrationConflict
		}
		var event nativeLifecycleEvent
		err := tx.Where("event_id=?", in.EventID).Take(&event).Error
		if err == nil {
			if event.DeviceID != in.DeviceID || event.RequestSHA256 != digest {
				return ErrNativeRegistrationConflict
			}
			alreadyApplied = event.Applied
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		var pending int64
		if err := tx.Model(&nativeLifecycleEvent{}).Where("device_id=? AND applied=false", in.DeviceID).Count(&pending).Error; err != nil {
			return err
		}
		if pending > 0 {
			return errors.New("previous runtime lifecycle still pending")
		}
		// Renumber advances resource_version; deletion intentionally uses the
		// current version without incrementing it. Equal-version deletion must
		// therefore follow renumber, but an equal-version new renumber cannot.
		if owner.Deleting || in.Generation < owner.LifecycleGeneration || (in.Generation == owner.LifecycleGeneration && in.Kind != "device_deletion") {
			return ErrNativeRegistrationConflict
		}
		if in.Kind == "device_renumber" {
			r := tx.Model(&model.Device{}).Where("id=? AND tenant_id=?", in.DeviceID, owner.TenantID).Update("device_number", in.DeviceNumber)
			if r.Error != nil {
				return r.Error
			}
			if r.RowsAffected != 1 {
				return ErrNativeRegistrationConflict
			}
		} else if in.Kind == "administrative_state" {
			r := tx.Model(&model.Device{}).Where("id=? AND tenant_id=?", in.DeviceID, owner.TenantID).Update("is_enabled", in.State)
			if r.Error != nil {
				return r.Error
			}
			if r.RowsAffected != 1 {
				return ErrNativeRegistrationConflict
			}
		} else {
			// Retained deleted projections must not count as online. This is an
			// administrative removal, not a transport disconnect: do not emit an
			// offline event or change last_offline_time. Disabled projections are
			// deliberately excluded from subsequent broker presence projection.
			voucher, _ := json.Marshal(map[string]string{"username": "deleted-" + uuid.NewString()})
			hash := sha256.Sum256(voucher)
			r := tx.Model(&model.Device{}).Where("id=? AND tenant_id=?", in.DeviceID, owner.TenantID).Updates(map[string]any{"voucher": string(voucher), "is_enabled": "disabled", "is_online": 0})
			if r.Error != nil {
				return r.Error
			}
			if r.RowsAffected != 1 {
				return ErrNativeRegistrationConflict
			}
			if err := tx.Model(&owner).Updates(map[string]any{"deleting": true, "active": false, "voucher_sha256": hex.EncodeToString(hash[:])}).Error; err != nil {
				return err
			}
		}
		if err := tx.Model(&owner).Update("lifecycle_generation", in.Generation).Error; err != nil {
			return err
		}
		return tx.Create(&nativeLifecycleEvent{EventID: in.EventID, DeviceID: in.DeviceID, RequestSHA256: digest, Generation: in.Generation, Applied: in.Kind == "device_renumber" || (in.Kind == "administrative_state" && in.State == "enabled")}).Error
	})
	if err != nil || alreadyApplied || (in.Kind != "device_deletion" && !(in.Kind == "administrative_state" && in.State == "disabled")) {
		return err
	}
	if in.Kind == "administrative_state" {
		return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 72311031))", in.DeviceID).Error; err != nil {
				return err
			}
			var pending int64
			if err := tx.Table("native_runtime_credential_leases").Where("device_id=? AND revoked_ack_at IS NULL AND expires_at>now()", in.DeviceID).Count(&pending).Error; err != nil {
				return err
			}
			if pending > 0 {
				return errors.New("disabled device broker leases still active")
			}
			return tx.Model(&nativeLifecycleEvent{}).Where("event_id=? AND request_sha256=?", in.EventID, digest).Update("applied", true).Error
		})
	}
	if err := ConfirmNativeCredentialRevocation(ctx, db, in.DeviceID); err != nil {
		return err
	}
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 72311031))", in.DeviceID).Error; err != nil {
			return err
		}
		var event nativeLifecycleEvent
		if err := tx.Where("event_id=? AND request_sha256=?", in.EventID, digest).Take(&event).Error; err != nil {
			return err
		}
		if event.Applied {
			return nil
		}
		var owner nativeRuntimeRegistration
		if err := tx.Where("device_id=? AND native_tenant_id=? AND deployment_id=? AND deleting=true", in.DeviceID, tenant, deployment).Take(&owner).Error; err != nil {
			return ErrNativeRegistrationConflict
		}
		// Keep the disabled runtime tombstone: physical deletion can cascade into
		// telemetry/command history or fail on event/OTA foreign keys. The native
		// owner hides the device only after this receipt, while broker access is
		// already revoked and registration cannot reactivate a deleting identity.
		// Reservation state describes physical row ownership, not device access.
		// The retained row still requires an active reservation at startup. Its
		// deleting owner and disabled runtime fence access and prevent recreation.
		// Only a transaction physically deleting the row may tombstone its ID.
		var reservation model.DeviceIDReservation
		if err := tx.Where("id=? AND tenant_id=? AND state='active' AND deleted_at IS NULL", in.DeviceID, owner.TenantID).Take(&reservation).Error; err != nil {
			return model.ErrDeviceIdentityState
		}
		return tx.Model(&event).Update("applied", true).Error
	})
}
