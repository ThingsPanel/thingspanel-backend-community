package controladmission

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"gorm.io/gorm"
	"project/internal/brokercommands"
	bc "project/internal/brokercontract"
	"project/internal/brokerplugin"
	downlink "project/internal/downlink/message"
	"project/internal/model"
	processor "project/internal/processor/encode"
)

func ExpectedDownlinkType(kind string) (downlink.MessageType, string, error) {
	switch kind {
	case "command":
		return downlink.MessageTypeCommand, processor.ScriptTypeCommand, nil
	case "telemetry":
		return downlink.MessageTypeTelemetry, processor.ScriptTypeTelemetryDownlink, nil
	case "attribute":
		return downlink.MessageTypeAttributeSet, processor.ScriptTypeAttributeDownlink, nil
	case "attribute_get":
		return downlink.MessageTypeAttributeGet, "", nil
	}
	return "", "", fmt.Errorf("%w: unsupported expected message family", brokercommands.ErrRejected)
}
func PrepareExpectedDownlink(ctx context.Context, db *gorm.DB, ed *model.ExpectedData) (brokercommands.PreparedCommand, string, error) {
	var prepared brokercommands.PreparedCommand
	typ, scriptType, err := ExpectedDownlinkType(ed.SendType)
	if err != nil {
		return prepared, "", err
	}
	if len(ed.Payload) == 0 || len(ed.Payload) > brokercommands.MaxCommandPayload {
		return prepared, "", brokercommands.ErrInvalid
	}
	if err := bc.ValidateUniqueJSON([]byte(ed.Payload)); err != nil {
		return prepared, "", err
	}
	decoder := json.NewDecoder(strings.NewReader(ed.Payload))
	decoder.UseNumber()
	var data map[string]interface{}
	if err := decoder.Decode(&data); err != nil || data == nil {
		return prepared, "", brokercommands.ErrInvalid
	}
	if typ == downlink.MessageTypeCommand {
		if method, ok := data["method"].(string); !ok || strings.TrimSpace(method) == "" {
			return prepared, "", brokercommands.ErrInvalid
		}
	}
	// Timeout is server-owned metadata, never part of the device command payload.
	if typ == downlink.MessageTypeCommand {
		delete(data, "ack_timeout_seconds")
	}
	var target string
	err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		current := ed.DeviceID
		seen := map[string]bool{}
		var root model.Device
		for depth := 0; depth < 8; depth++ {
			if seen[current] {
				return brokercommands.ErrRejected
			}
			seen[current] = true
			// GORM adds the destination's existing primary key to the WHERE clause.
			// Each ancestor lookup must start without the previous child's ID.
			root = model.Device{}
			if err := tx.Select("id, tenant_id, parent_id, device_number, device_config_id, access_way, service_access_id").Where("id=? AND tenant_id=?", current, ed.TenantID).Take(&root).Error; err != nil {
				return err
			}
			pluginRoute, routeErr := brokerplugin.Resolve(tx.WithContext(ctx), &root)
			if routeErr != nil {
				return routeErr
			}
			if pluginRoute != nil || root.ParentID == nil || *root.ParentID == "" {
				target = root.ID
				break
			}
			current = *root.ParentID
		}
		if target == "" {
			return brokercommands.ErrRejected
		}
		cfg := ""
		if root.DeviceConfigID != nil {
			cfg = *root.DeviceConfigID
		}
		fingerprint, script, snapshot, err := ReadDownlinkFingerprint(ctx, tx, ed.TenantID, ed.DeviceID, target, cfg, scriptType)
		if err != nil {
			return err
		}
		deviceType := snapshot.Devices[0].DeviceType
		if snapshot.Plugin != nil {
			prepared.LegacyTelemetryID = snapshot.Plugin.ServiceType == 1 && typ == downlink.MessageTypeTelemetry
			prepared.TransportRoute, err = brokercommands.CapturePluginRoute(tx, ed.TenantID, target)
			if err != nil {
				return err
			}
			deviceType = SnapshotWireDeviceType(snapshot)
		}
		nested, err := TransformDurableDownlinkData(data, snapshot, deviceType)
		if err != nil {
			return err
		}
		raw, err := json.Marshal(nested)
		if err != nil {
			return err
		}
		prepared.Message = downlink.Message{DeviceID: ed.DeviceID, DeviceNumber: root.DeviceNumber, DeviceType: deviceType, DeviceConfigID: cfg, Type: typ, Data: raw, TopicPrefix: SnapshotTopicPrefix(snapshot)}
		prepared.ConfigurationSHA256 = fingerprint
		prepared.MappingVersion = EffectiveMappingVersion(snapshot.MappingVersion)
		prepared.Encoded = append([]byte(nil), raw...)
		if script != nil {
			if script.Content == nil || *script.Content == "" {
				return brokercommands.ErrRejected
			}
			encoded, err := processor.Run(ctx, *script.Content, raw)
			if err != nil {
				return err
			}
			prepared.Encoded = []byte(encoded)
		}
		if len(prepared.Encoded) == 0 || len(prepared.Encoded) > brokercommands.MaxCommandPayload {
			return brokercommands.ErrInvalid
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	return prepared, target, err
}
func ValidateExpectedDownlinkSnapshot(ctx context.Context, tx *gorm.DB, row brokercommands.Row, p brokercommands.PreparedCommand) error {
	typ, scriptType, err := ExpectedDownlinkType(DurableControlKind(row.Intent))
	if err != nil {
		return err
	}
	if p.Message.Type != typ || p.Message.DeviceID != row.DeviceID || p.Message.Topic != "" {
		return brokercommands.ErrRejected
	}
	fingerprint, _, snapshot, err := ReadDownlinkFingerprint(ctx, tx, row.TenantID, row.DeviceID, row.TargetDeviceID, p.Message.DeviceConfigID, scriptType)
	if err != nil {
		return err
	}
	if snapshot.Plugin != nil && p.TransportRoute == nil && len(snapshot.Devices) > 0 {
		last := snapshot.Devices[len(snapshot.Devices)-1]
		if last.ParentID != nil && *last.ParentID != "" {
			return brokercommands.ErrFenced
		}
	}
	legacy := snapshot.Plugin != nil && snapshot.Plugin.ServiceType == 1 && typ == downlink.MessageTypeTelemetry
	if p.LegacyTelemetryID != legacy {
		return brokercommands.ErrFenced
	}
	if len(snapshot.Devices) == 0 || p.Message.DeviceNumber != snapshot.Devices[len(snapshot.Devices)-1].DeviceNumber || p.Message.TopicPrefix != SnapshotTopicPrefix(snapshot) || p.Message.DeviceType != SnapshotWireDeviceType(snapshot) || EffectiveMappingVersion(p.MappingVersion) != EffectiveMappingVersion(snapshot.MappingVersion) || fingerprint != p.ConfigurationSHA256 {
		return brokercommands.ErrFenced
	}
	return nil
}
func DurableControlKind(intent string) string {
	return strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(intent, "expected."), "control."), "native_automation.")
}
func StandardControlRoute(kind string) string {
	switch kind {
	case "telemetry":
		return "api/v1/telemetry/datas/pub"
	case "attribute":
		return "api/v1/attribute/datas/pub"
	case "attribute_get":
		return "api/v1/attribute/datas/get"
	}
	return ""
}
func SnapshotWireDeviceType(snapshot CommandFingerprintSnapshot) string {
	if snapshot.Plugin != nil && snapshot.Plugin.ServiceType == 2 {
		return "1"
	}
	if len(snapshot.Devices) == 0 {
		return ""
	}
	return snapshot.Devices[0].DeviceType
}
