package service

import (
	"context"
	"encoding/json"
	"testing"
)

func TestNativeModbusRejectsInvalidBeforeDatabase(t *testing.T) {
	for _, kind := range []string{"standalone", "gateway", "subdevice"} {
		if err := ProjectNativeModbus(context.Background(), nil, "", NativeModbusProjection{DeviceKind: kind}); err != ErrNativeRegistrationInvalid {
			t.Fatalf("invalid tenant accepted: %s", kind)
		}
	}
}

func TestNativeModbusDirectRequiresApprovedTarget(t *testing.T) {
	t.Setenv("TP_MODBUS_DIRECT_ALLOWED_TARGETS", "192.0.2.10:502")
	t.Setenv("TP_MODBUS_DIRECT_ALLOWED_TENANTS", "15ed9916-6e08-5428-9548-301bcef62492")
	base := NativeModbusProjection{DeviceID: "60214822-d77e-4b33-b749-962902141fb2", TemplateID: "859a8cc6-4372-4486-9aa2-e10edd4c7536", DeviceNumber: "test", DeviceKind: "standalone", Host: "192.0.2.11", Port: 502, UnitID: 1}
	tenant := "15ed9916-6e08-5428-9548-301bcef62492"
	if err := ProjectNativeModbus(context.Background(), nil, tenant, base); err != ErrNativeRegistrationInvalid {
		t.Fatal("unapproved target accepted")
	}
	base.Host = "192.0.2.10"
	base.UnitID = 248
	if err := ProjectNativeModbus(context.Background(), nil, tenant, base); err != ErrNativeRegistrationInvalid {
		t.Fatal("invalid station accepted")
	}
	base.UnitID = 1
	base.Parameters = map[string]interface{}{"CommandRawList": []interface{}{}}
	if err := ProjectNativeModbus(context.Background(), nil, tenant, base); err != ErrNativeRegistrationInvalid {
		t.Fatal("empty read commands accepted")
	}
}

func TestNativeModbusNonLoginVouchersAreUnique(t *testing.T) {
	a, b := nativeModbusNonLoginVoucher("device-a"), nativeModbusNonLoginVoucher("device-b")
	if string(a) == string(b) || string(a) == "{}" {
		t.Fatal("different devices share voucher")
	}
	var marker map[string]string
	if json.Unmarshal(a, &marker) != nil || len(marker) != 1 || marker["native_modbus_device"] != "device-a" {
		t.Fatal("unexpected login credential")
	}
}
