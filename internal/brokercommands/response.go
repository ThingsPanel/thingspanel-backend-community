package brokercommands

import (
	"time"

	"github.com/spf13/viper"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func DeviceAcknowledgementTimeout() time.Duration {
	if timeout := viper.GetDuration("mqtt.command_ack_timeout"); timeout > 0 {
		return timeout
	}
	return 30 * time.Second
}

// Lock in dispatch order. A gateway can still be online after a child has
// moved or been disabled, and the sweep may not yet have run at the cutoff.
func validateNativeReceipt(tx *gorm.DB, command Row) error {
	binding, err := activeBinding(tx, command.TenantID, command.TargetDeviceID)
	if err != nil {
		return err
	}
	if binding.BrokerCell != command.RouteCell || binding.RouteEpoch != command.RouteEpoch {
		return ErrFenced
	}
	var current Row
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", command.ID).Take(&current).Error; err != nil {
		return err
	}
	if err := checkDevicePair(tx, current.TenantID, current.DeviceID, current.TargetDeviceID); err != nil {
		return err
	}
	now := time.Now().UTC()
	if !now.Before(current.ExpiresAt) || (current.State == StateBrokerAccepted && !now.Before(current.UpdatedAt.Add(DeviceAcknowledgementTimeout()))) {
		return ErrState
	}
	return nil
}

// Match the persisted intent, never infer the response family from an ID.
func (r Row) ExpectsCommandResponse() bool {
	switch r.Intent {
	case "device.command", "device.command.plan", "automation.command", "expected.command", "native_automation.command":
		return true
	}
	return false
}

func (r Row) ExpectsAttributeResponse() bool {
	switch r.Intent {
	case "expected.attribute", "control.attribute", "native_automation.attribute":
		return true
	}
	return false
}
