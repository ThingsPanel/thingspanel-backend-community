package service

import (
	"context"
	"errors"
	"testing"

	"project/internal/model"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func TestDisableNativeModbusOnlyOwnHistoricalProjection(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err = db.AutoMigrate(&model.Device{}, &model.DeviceConfig{}); err != nil {
		t.Fatal(err)
	}
	const id = "60214822-d77e-4b33-b749-962902141fb2"
	protocol := "MODBUS_TCP"
	cfg := model.DeviceConfig{ID: "config", TenantID: "tenant", Name: "meter", DeviceType: "1", ProtocolType: &protocol}
	device := model.Device{ID: id, DeviceConfigID: &cfg.ID, TenantID: cfg.TenantID, DeviceNumber: "meter", IsEnabled: "enabled", ActivateFlag: "active", IsOnline: 1}
	if err = db.Create(&cfg).Error; err != nil {
		t.Fatal(err)
	}
	if err = db.Create(&device).Error; err != nil {
		t.Fatal(err)
	}
	disable := func(tenant string) error {
		return DisableNativeModbus(context.Background(), db, nativeTenantIdentity(tenant), id)
	}
	if err = disable("tenant"); !errors.Is(err, ErrNativeRegistrationInvalid) {
		t.Fatalf("non-projection accepted: %v", err)
	}
	if err = db.Model(&cfg).Update("additional_info", `{"native_modbus_projection":true}`).Error; err != nil {
		t.Fatal(err)
	}
	if err = disable("other"); !errors.Is(err, ErrNativeRegistrationInvalid) {
		t.Fatalf("cross-tenant disable accepted: %v", err)
	}
	check := func(enabled string, online int16) {
		t.Helper()
		var got model.Device
		if err := db.Where("id=?", id).First(&got).Error; err != nil || got.IsEnabled != enabled || got.IsOnline != online {
			t.Fatalf("enabled=%q online=%d err=%v", got.IsEnabled, got.IsOnline, err)
		}
	}
	check("enabled", 1)
	for i := 0; i < 2; i++ {
		if err = disable("tenant"); err != nil {
			t.Fatal(err)
		}
		check("disabled", 0)
	}
}

func TestModbusDirectRuntimeTargetAllowedRechecksBothScopes(t *testing.T) {
	t.Setenv("TP_MODBUS_DIRECT_ALLOWED_TENANTS", nativeTenantIdentity("a"))
	t.Setenv("TP_MODBUS_DIRECT_ALLOWED_TARGETS", "192.168.1.10:502")
	if !ModbusDirectRuntimeTargetAllowed("a", "192.168.1.10", 502) ||
		ModbusDirectRuntimeTargetAllowed("b", "192.168.1.10", 502) ||
		ModbusDirectRuntimeTargetAllowed("a", "192.168.1.10", 503) {
		t.Fatal("direct approval must match both tenant and exact target")
	}
	t.Setenv("TP_MODBUS_DIRECT_ALLOWED_TARGETS", "")
	if ModbusDirectRuntimeTargetAllowed("a", "192.168.1.10", 502) {
		t.Fatal("revoked target remained allowed")
	}
}
