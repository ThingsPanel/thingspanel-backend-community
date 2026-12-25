package service

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"strconv"
	"strings"

	"project/internal/model"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// DisableNativeModbus retires an existing tenant-owned legacy projection.
// Only Encore may accept a new activation request or application receipt.
func DisableNativeModbus(ctx context.Context, db *gorm.DB, tenant, id string) error {
	if _, e := uuid.Parse(id); e != nil {
		return ErrNativeRegistrationInvalid
	}
	return db.Session(&gorm.Session{Logger: logger.Discard}).WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var d model.Device
		if e := tx.Where("id=?", id).First(&d).Error; e != nil {
			return e
		}
		if nativeTenantIdentity(d.TenantID) != tenant || d.DeviceConfigID == nil {
			return ErrNativeRegistrationInvalid
		}
		var c model.DeviceConfig
		if e := tx.Where("id=? AND tenant_id=? AND protocol_type=? AND device_type IN ?", *d.DeviceConfigID, d.TenantID, "MODBUS_TCP", []string{"1", "2", "3"}).First(&c).Error; e != nil {
			return e
		}
		var marker map[string]interface{}
		if c.AdditionalInfo == nil || json.Unmarshal([]byte(*c.AdditionalInfo), &marker) != nil || marker["native_modbus_projection"] != true {
			return ErrNativeRegistrationInvalid
		}
		return tx.Model(&model.Device{}).Where("id=? AND tenant_id=?", id, d.TenantID).Updates(map[string]interface{}{"is_enabled": "disabled", "is_online": 0}).Error
	})
}

// ModbusDirectRuntimeTargetAllowed rechecks current tenant and destination approval on every plugin refresh.
func ModbusDirectRuntimeTargetAllowed(legacyTenant, host string, port int) bool {
	tenant := nativeTenantIdentity(legacyTenant)
	allowed := false
	for _, entry := range strings.Split(os.Getenv("TP_MODBUS_DIRECT_ALLOWED_TENANTS"), ",") {
		if strings.TrimSpace(entry) == tenant {
			allowed = true
		}
	}
	if !allowed {
		return false
	}
	target := net.JoinHostPort(host, strconv.Itoa(port))
	for _, entry := range strings.Split(os.Getenv("TP_MODBUS_DIRECT_ALLOWED_TARGETS"), ",") {
		if strings.TrimSpace(entry) == target {
			return true
		}
	}
	return false
}
