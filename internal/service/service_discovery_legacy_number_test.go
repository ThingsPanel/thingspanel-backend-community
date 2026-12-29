package service

import (
	"project/internal/model"
	"testing"
)

func TestScopedServiceDiscoveryLegacyNumber(t *testing.T) {
	access := &model.ServiceAccess{ID: "access-a", TenantID: "tenant-a"}
	external := "tp-existing"
	original := `{"remote_id":"meter"}`
	explicit := `{"remote_id":"meter","device_number":"tp-existing"}`
	wrong := `{"remote_id":"meter","device_number":"other"}`
	otherAccess := "access-b"
	dev := model.Device{TenantID: access.TenantID, ServiceAccessID: &access.ID, DeviceNumber: serviceDeviceNumber(access.TenantID, access.ID, external), ProtocolConfig: &original}
	tests := []struct {
		name     string
		dev      model.Device
		external string
		want     bool
	}{
		{"old namespaced row missing external", dev, external, true},
		{"different external", dev, "tp-other", false},
		{"empty external", dev, "", false},
	}
	d := dev
	d.ProtocolConfig = &explicit
	tests = append(tests, struct {
		name     string
		dev      model.Device
		external string
		want     bool
	}{"new explicit", d, external, true})
	d = dev
	d.ProtocolConfig = &wrong
	tests = append(tests, struct {
		name     string
		dev      model.Device
		external string
		want     bool
	}{"conflict explicit", d, external, false})
	d = dev
	d.TenantID = "tenant-b"
	tests = append(tests, struct {
		name     string
		dev      model.Device
		external string
		want     bool
	}{"foreign tenant", d, external, false})
	d = dev
	d.ServiceAccessID = &otherAccess
	tests = append(tests, struct {
		name     string
		dev      model.Device
		external string
		want     bool
	}{"different access", d, external, false})
	d = dev
	d.ServiceAccessID = nil
	tests = append(tests, struct {
		name     string
		dev      model.Device
		external string
		want     bool
	}{"not service-bound", d, external, false})
	d = dev
	d.DeviceNumber = external
	tests = append(tests, struct {
		name     string
		dev      model.Device
		external string
		want     bool
	}{"pre-namespaced legacy external", d, external, true})
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := matchesServiceDiscoveryDevice(access, &tt.dev, tt.external); got != tt.want {
				t.Fatalf("got %v want %v", got, tt.want)
			}
		})
	}
}
