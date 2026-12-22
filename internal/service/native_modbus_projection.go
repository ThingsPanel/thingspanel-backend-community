package service

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"net"
	"os"
	"project/internal/dal"
	"project/internal/model"
	"strconv"
	"strings"
	"time"
)

type NativeModbusProjection struct {
	OnlinePolicy *struct {
		Mode           string `json:"mode"`
		TimeoutSeconds int    `json:"timeoutSeconds"`
	} `json:"onlinePolicy"`

	Host               string                 `json:"host"`
	Port               int                    `json:"port"`
	UnitID             int                    `json:"unitId"`
	DeviceID           string                 `json:"deviceId"`
	MarketTemplateID   string                 `json:"marketTemplateId,omitempty"`
	MarketModelID      string                 `json:"marketModelId,omitempty"`
	TemplateID         string                 `json:"templateId"`
	Name               string                 `json:"name"`
	DeviceNumber       string                 `json:"deviceNumber"`
	DeviceKind         string                 `json:"deviceKind"`
	GatewayID          string                 `json:"gatewayId"`
	RegistrationPacket string                 `json:"registrationPacket"`
	SubdeviceAddress   string                 `json:"subdeviceAddress"`
	Parameters         map[string]interface{} `json:"parameters"`
}

// ProjectNativeModbus projects a tenant-owned native gateway or child for the original plugin.
func ProjectNativeModbus(ctx context.Context, db *gorm.DB, tenant string, in NativeModbusProjection) error {
	valid := func(s string) bool { u, e := uuid.Parse(s); return e == nil && u != uuid.Nil && u.String() == s }
	if !valid(tenant) || !valid(in.DeviceID) || !valid(in.TemplateID) || in.DeviceNumber == "" || len(in.DeviceNumber) > 36 || len(in.Name) > 255 {
		return ErrNativeRegistrationInvalid
	}
	if in.DeviceKind != "gateway" && in.DeviceKind != "subdevice" && in.DeviceKind != "standalone" {
		return ErrNativeRegistrationInvalid
	}
	if in.DeviceKind == "gateway" && (len(in.RegistrationPacket) < 8 || len(in.RegistrationPacket) > 128) {
		return ErrNativeRegistrationInvalid
	}
	if in.DeviceKind == "standalone" {
		tenantAllowed := false
		for _, entry := range strings.Split(os.Getenv("TP_MODBUS_DIRECT_ALLOWED_TENANTS"), ",") {
			if strings.TrimSpace(entry) == tenant {
				tenantAllowed = true
			}
		}
		if !tenantAllowed {
			return ErrNativeRegistrationInvalid
		}
		allowed := false
		target := net.JoinHostPort(in.Host, strconv.Itoa(in.Port))
		for _, entry := range strings.Split(os.Getenv("TP_MODBUS_DIRECT_ALLOWED_TARGETS"), ",") {
			if strings.TrimSpace(entry) == target {
				allowed = true
			}
		}
		if !allowed {
			return ErrNativeRegistrationInvalid
		}
		if in.Host == "" || len(in.Host) > 253 || strings.ContainsAny(in.Host, "/\\?#@ \t\n\r") || in.Port < 1 || in.Port > 65535 || in.UnitID < 1 || in.UnitID > 247 {
			return ErrNativeRegistrationInvalid
		}
		if strings.Contains(in.Host, ":") && net.ParseIP(in.Host) == nil {
			return ErrNativeRegistrationInvalid
		}
	}
	if in.DeviceKind == "subdevice" {
		a, e := strconv.Atoi(in.SubdeviceAddress)
		if e != nil || a < 1 || a > 247 || !valid(in.GatewayID) {
			return ErrNativeRegistrationInvalid
		}
		rows, ok := in.Parameters["CommandRawList"].([]interface{})
		if !ok || len(rows) < 1 || len(rows) > 64 {
			return ErrNativeRegistrationInvalid
		}
	}
	if in.DeviceKind == "standalone" {
		rows, ok := in.Parameters["CommandRawList"].([]interface{})
		if !ok || len(rows) < 1 || len(rows) > 64 {
			return ErrNativeRegistrationInvalid
		}
	}
	return db.Session(&gorm.Session{Logger: logger.Discard}).WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var sources []string
		if e := tx.Table("users").Distinct("tenant_id").Where("tenant_id IS NOT NULL AND tenant_id <> ''").Pluck("tenant_id", &sources).Error; e != nil {
			return e
		}
		source := ""
		for _, s := range sources {
			if nativeTenantIdentity(s) == tenant {
				if source != "" && source != s {
					return ErrNativeRegistrationConflict
				}
				source = s
			}
		}
		if source == "" {
			return ErrNativeRegistrationInvalid
		}
		if e := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?,72311031))", in.DeviceID).Error; e != nil {
			return e
		}
		var old model.Device
		e := tx.Where("id=?", in.DeviceID).First(&old).Error
		if e == nil && (old.TenantID != source || old.DeviceConfigID == nil || *old.DeviceConfigID != in.TemplateID) {
			return ErrNativeRegistrationConflict
		}
		if e != nil && !errors.Is(e, gorm.ErrRecordNotFound) {
			return e
		}
		if in.DeviceKind == "subdevice" {
			var p model.Device
			if e := tx.Where("id=? AND tenant_id=?", in.GatewayID, source).First(&p).Error; e != nil {
				return e
			}
			var parentConfig model.DeviceConfig
			if p.DeviceConfigID == nil || tx.Where("id=? AND tenant_id=? AND device_type=?", *p.DeviceConfigID, source, "2").First(&parentConfig).Error != nil {
				return ErrNativeRegistrationInvalid
			}
			if p.Protocol == nil || *p.Protocol != "MODBUS_TCP" {
				return ErrNativeRegistrationInvalid
			}
		}
		protocol, access, kind := "MODBUS_TCP", "A", "2"
		if in.DeviceKind == "subdevice" {
			kind = "3"
		}
		if in.DeviceKind == "standalone" {
			kind = "1"
		}
		heartbeat, timeout := 0, 0
		if in.OnlinePolicy != nil {
			p := in.OnlinePolicy
			if p.TimeoutSeconds < 1 || p.TimeoutSeconds > 86400 {
				return ErrNativeRegistrationInvalid
			}
			switch p.Mode {
			case "transport":
			case "heartbeat":
				heartbeat = p.TimeoutSeconds
			case "activity":
				timeout = p.TimeoutSeconds
			default:
				return ErrNativeRegistrationInvalid
			}
		} else if in.DeviceKind == "subdevice" || in.DeviceKind == "standalone" {
			timeout = 60
			if rows, ok := in.Parameters["CommandRawList"].([]interface{}); ok {
				for _, row := range rows {
					if r, ok := row.(map[string]interface{}); ok {
						if i, ok := r["Interval"].(float64); ok && int(i)*3 > timeout {
							timeout = int(i) * 3
						}
					}
				}
			}
			if timeout > 86400 {
				timeout = 86400
			}
		}
		otherBytes, _ := json.Marshal(map[string]int{"heartbeat": heartbeat, "online_timeout": timeout})
		other := string(otherBytes)
		config, _ := json.Marshal(in.Parameters)
		configString := string(config)
		now := time.Now().UTC()
		var prior model.DeviceConfig
		if e := tx.Where("id=?", in.TemplateID).First(&prior).Error; e != nil && !errors.Is(e, gorm.ErrRecordNotFound) {
			return e
		} else if e == nil && prior.TenantID != source {
			return ErrNativeRegistrationConflict
		}
		marker := map[string]interface{}{"native_modbus_projection": true}
		if valid(in.MarketTemplateID) && valid(in.MarketModelID) {
			marker["market_template_id"] = in.MarketTemplateID
			marker["market_model_id"] = in.MarketModelID
		}
		markerJSON, _ := json.Marshal(marker)
		dc := model.DeviceConfig{AdditionalInfo: stringPtrModbus(string(markerJSON)), OtherConfig: &other, ID: in.TemplateID, Name: in.Name, DeviceType: kind, ProtocolType: &protocol, ProtocolConfig: &configString, TenantID: source, CreatedAt: now, UpdatedAt: now}
		if e := tx.Save(&dc).Error; e != nil {
			return e
		}
		voucher, _ := json.Marshal(map[string]string{"reg_pkg": in.RegistrationPacket})
		if in.DeviceKind != "gateway" {
			voucher = nativeModbusNonLoginVoucher(in.DeviceID)
		}
		if old.ID == "" {
			if e := tx.Create(&dal.DeviceIDReservation{ID: in.DeviceID, TenantID: source, State: "active", CreatedAt: now}).Error; e != nil {
				return ErrNativeRegistrationConflict
			}
			old = model.Device{ID: in.DeviceID, TenantID: source, CreatedAt: &now}
		}
		if in.DeviceKind == "standalone" {
			raw, _ := json.Marshal(map[string]interface{}{"host": in.Host, "port": in.Port, "unitId": in.UnitID})
			value := string(raw)
			old.ProtocolConfig = &value
			old.ParentID = nil
			old.SubDeviceAddr = nil
		}
		old.Name = &in.Name
		old.DeviceNumber = in.DeviceNumber
		old.DeviceConfigID = &in.TemplateID
		old.Voucher = string(voucher)
		old.Protocol = &protocol
		old.AccessWay = &access
		old.IsEnabled = "enabled"
		old.ActivateFlag = "active"
		old.UpdateAt = &now
		if in.DeviceKind == "subdevice" {
			old.ParentID = &in.GatewayID
			old.SubDeviceAddr = &in.SubdeviceAddress
		}
		return tx.Save(&old).Error
	})
}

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

func stringPtrModbus(s string) *string { return &s }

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

func nativeModbusNonLoginVoucher(deviceID string) []byte {
	data, _ := json.Marshal(map[string]string{"native_modbus_device": deviceID})
	return data
}
