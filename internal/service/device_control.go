package service

import (
	"errors"
	"gorm.io/gorm"
	cb "project/internal/controlbinding"
	"project/internal/controlstore"
	"project/internal/downlink"
)

var errControlBus = errors.New("control queue unavailable")

func (t *TelemetryData) ExecuteBoundControl(db *gorm.DB, tenant, id, actor, key string, request cb.Execution) error {
	if t.downlinkBus == nil {
		return errControlBus
	}
	target, err := controlstore.Reserve(db, tenant, id, actor, key, request)
	if err != nil {
		return err
	}
	// Payload is complete. Do not select a script, custom topic, gateway or plugin.
	if !t.downlinkBus.TryPublishTelemetry(&downlink.Message{DeviceID: id, DeviceNumber: target.Number, DeviceType: "1", Type: downlink.MessageTypeTelemetry, Data: target.Payload, MessageID: target.LogID}) {
		return errControlBus
	}
	return nil
}
