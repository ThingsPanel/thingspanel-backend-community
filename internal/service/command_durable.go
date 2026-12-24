package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"project/internal/brokercommands"
	"project/internal/downlink"
	"project/internal/model"
	"project/internal/processor"
	"project/pkg/constant"
	"project/pkg/controladmission"
	"project/pkg/global"

	"github.com/spf13/viper"
	"gorm.io/gorm"
)

const (
	commandInputIngressV1   = "ingress_v1"
	automationCallerID      = "system:automation"
	manualCommandIntent     = "device.command"
	automationCommandIntent = "automation.command"
	defaultCommandTTL       = 30 * time.Second
)

type canonicalCommandRequest = controladmission.CanonicalCommandRequest

func isIngressV1Commands() bool {
	return viper.GetString("mqtt.input_profile") == commandInputIngressV1
}

func durableCommandIdentity(operationType, operatorID string) (callerID, intent string, err error) {
	switch operationType {
	case strconv.Itoa(constant.Manual):
		if operatorID == "" {
			return "", "", errors.New("manual command requires an authenticated caller ID")
		}
		return operatorID, manualCommandIntent, nil
	case strconv.Itoa(constant.Auto):
		return "", "", errors.New("automated commands are disabled for ingress_v1 until an auditable automation policy context is available")
	default:
		return "", "", fmt.Errorf("unsupported command operation type %q", operationType)
	}
}

// ValidateDurableCommandCaller is intended for the dispatcher Claim guard. It
// rechecks the user, tenant, and the same configured Casbin route as the HTTP
// endpoint; machine-originated commands remain fail-closed until they carry a
// separately reviewable policy identity and revision.
func ValidateDurableCommandCaller(ctx context.Context, tx *gorm.DB, row brokercommands.Row) error {
	if ctx == nil || tx == nil || row.TenantID == "" || row.CallerID == "" {
		return errors.New("durable command caller context is incomplete")
	}
	if strings.HasPrefix(row.Intent, "expected.") {
		return validateExpectedDownlinkCaller(ctx, tx, row)
	}
	if strings.HasPrefix(row.Intent, "control.") {
		return validateStandardControlCaller(ctx, tx, row)
	}
	if row.Intent == automationCommandIntent {
		return ValidateAutomationCommand(ctx, tx, row)
	}
	if strings.HasPrefix(row.Intent, nativeAutomationPrefix) {
		return ValidateNativeAutomationCommand(ctx, tx, row)
	}
	if (row.Intent != manualCommandIntent && row.Intent != plannedCommandIntent) || row.CallerID == automationCallerID {
		return fmt.Errorf("%w: caller has no supported auditable authorization policy", brokercommands.ErrRejected)
	}
	var user model.User
	if err := tx.WithContext(ctx).Select("tenant_id, status").Where("id = ?", row.CallerID).Take(&user).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return fmt.Errorf("%w: command caller no longer exists", brokercommands.ErrRejected)
		}
		return fmt.Errorf("durable command caller is unavailable: %w", err)
	}
	if user.Status == nil || *user.Status != "N" || user.TenantID == nil || *user.TenantID != row.TenantID {
		return fmt.Errorf("%w: caller is disabled or outside the command tenant", brokercommands.ErrRejected)
	}
	if global.CasbinEnforcer == nil {
		return errors.New("durable command authorization is unavailable")
	}
	const route = "api/v1/command/datas/pub"
	configured := global.CasbinEnforcer.GetFilteredNamedGroupingPolicy("g2", 0, route)
	if len(configured) == 0 {
		if row.Intent == plannedCommandIntent {
			return validatePlannedCommandFinal(ctx, tx, row)
		}
		return nil // Mirrors middleware's unconfigured-route behavior.
	}
	allowed, err := global.CasbinEnforcer.Enforce(row.CallerID, route, "allow")
	if err != nil {
		return fmt.Errorf("evaluate command route authorization: %w", err)
	}
	if !allowed {
		return fmt.Errorf("%w: caller is not authorized for the command route", brokercommands.ErrRejected)
	}
	if row.Intent == plannedCommandIntent {
		return validatePlannedCommandFinal(ctx, tx, row)
	}
	return nil
}

func durableCommandExpiry(req *model.PutMessageForCommand, now time.Time) time.Time {
	return controladmission.DurableCommandExpiry(req, now)
}

func canonicalizeCommand(req *model.PutMessageForCommand, target string) ([]byte, error) {
	return controladmission.CanonicalizeCommand(req, target)
}

type commandDeviceSnapshot = controladmission.CommandDeviceSnapshot

type commandConfigSnapshot = controladmission.CommandConfigSnapshot

type commandDefinitionSnapshot = controladmission.CommandDefinitionSnapshot

type commandScriptSnapshot = controladmission.CommandScriptSnapshot

type commandFingerprintSnapshot = controladmission.CommandFingerprintSnapshot

func readCommandFingerprint(ctx context.Context, tx *gorm.DB, tenant, logicalDeviceID, targetRootID, expectedConfigID string) (string, *model.DataScript, commandFingerprintSnapshot, error) {
	return controladmission.ReadCommandFingerprint(ctx, tx, tenant, logicalDeviceID, targetRootID, expectedConfigID)
}

func readDownlinkFingerprint(ctx context.Context, tx *gorm.DB, tenant, logicalDeviceID, targetRootID, expectedConfigID, scriptType string) (string, *model.DataScript, commandFingerprintSnapshot, error) {
	return controladmission.ReadDownlinkFingerprint(ctx, tx, tenant, logicalDeviceID, targetRootID, expectedConfigID, scriptType)
}

func prepareDurableDownlink(ctx context.Context, db *gorm.DB, message *downlink.Message, tenant, logicalDeviceID, targetRootID, deviceType string, commandData map[string]interface{}) (brokercommands.PreparedCommand, error) {
	prepared := brokercommands.PreparedCommand{Message: *message}
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		fingerprint, script, snapshot, err := readCommandFingerprint(ctx, tx, tenant, logicalDeviceID, targetRootID, message.DeviceConfigID)
		if err != nil {
			return err
		}
		if snapshot.Plugin != nil {
			prepared.TransportRoute, err = brokercommands.CapturePluginRoute(tx, tenant, targetRootID)
			if err != nil {
				return err
			}
			deviceType = snapshotWireDeviceType(snapshot)
		}
		if snapshot.Plugin == nil && snapshot.Devices[0].DeviceType != deviceType {
			return fmt.Errorf("%w: command device configuration changed while preparing", brokercommands.ErrFenced)
		}
		if message.TopicPrefix != snapshotTopicPrefix(snapshot) {
			return fmt.Errorf("%w: plugin socket prefix changed while preparing", brokercommands.ErrFenced)
		}
		transformed, err := transformDurableDownlinkData(commandData, snapshot, deviceType)
		if err != nil {
			return err
		}
		data, err := json.Marshal(transformed)
		if err != nil {
			return err
		}
		prepared.Message.Data = data
		prepared.Message.DeviceNumber = snapshot.Devices[len(snapshot.Devices)-1].DeviceNumber
		prepared.Message.DeviceType = deviceType
		prepared.ConfigurationSHA256 = fingerprint
		prepared.MappingVersion = effectiveMappingVersion(snapshot.MappingVersion)
		if script == nil {
			prepared.Encoded = append([]byte(nil), prepared.Message.Data...)
			return nil
		}
		if script.Content == nil || *script.Content == "" {
			return fmt.Errorf("%w: enabled command script has no content", brokercommands.ErrRejected)
		}
		encoded, err := processor.NewLuaExecutor().ExecuteEncode(ctx, *script.Content, prepared.Message.Data)
		if err != nil {
			return fmt.Errorf("encode command using accepted script: %w", err)
		}
		prepared.Encoded = []byte(encoded)
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return brokercommands.PreparedCommand{}, err
	}
	return prepared, nil
}

func transformDurableCommandData(payload map[string]interface{}, path []commandDeviceSnapshot, deviceType string) (map[string]interface{}, error) {
	return controladmission.TransformDurableCommandData(payload, path, deviceType)
}

func (c *CommandData) submitDurableCommand(ctx context.Context, operatorID, tenantID string, req *model.PutMessageForCommand, operationType string, device, target *model.Device, message *downlink.Message, deviceType string, commandData map[string]interface{}, hooks ...durablePreparationHook) (string, error) {
	if device == nil || target == nil || req == nil || message == nil {
		return "", errors.New("durable command input is incomplete")
	}
	if device.IsEnabled != "enabled" || target.IsEnabled != "enabled" {
		return "", errors.New("command target device is disabled")
	}
	if tenantID == "" {
		tenantID = device.TenantID
	}
	if device.TenantID != tenantID || target.TenantID != tenantID {
		return "", errors.New("command device not found")
	}
	callerID, intent, err := durableCommandIdentity(operationType, operatorID)
	if err != nil {
		return "", err
	}
	store := brokercommands.New(global.DB)
	prepared, err := prepareDurableDownlink(ctx, global.DB, message, tenantID, device.ID, target.ID, deviceType, commandData)
	if err != nil {
		return "", err
	}
	if len(prepared.Encoded) == 0 || len(prepared.Encoded) > brokercommands.MaxCommandPayload {
		return "", fmt.Errorf("%w: encoded command payload exceeds supported limit", brokercommands.ErrInvalid)
	}
	canonical, err := canonicalizeCommand(req, target.ID)
	if err != nil {
		return "", err
	}
	expiresAt := durableCommandExpiry(req, time.Now())
	messageBytes, err := json.Marshal(prepared)
	if err != nil {
		return "", fmt.Errorf("marshal prepared durable downlink: %w", err)
	}
	if err := ValidateDurableCommandCaller(ctx, global.DB, brokercommands.Row{
		TenantID: tenantID, CallerID: callerID, Intent: intent,
		DeviceID: device.ID, TargetDeviceID: target.ID, Payload: messageBytes,
	}); err != nil {
		return "", fmt.Errorf("authorize durable command: %w", err)
	}
	entry := durablePreparation{Request: brokercommands.Request{
		TenantID: tenantID, CallerID: callerID, Intent: intent, IdempotencyKey: req.IdempotencyKey,
		DeviceID: device.ID, TargetDeviceID: target.ID, CanonicalRequest: canonical,
		Payload: messageBytes, ExpiresAt: expiresAt,
	}, Prepared: prepared, Identify: req.Identify, OperationType: operationType}
	if len(hooks) > 0 {
		if len(hooks) != 1 || hooks[0] == nil {
			return "", brokercommands.ErrInvalid
		}
		return hooks[0](entry)
	}
	row, _, err := store.Submit(ctx, entry.Request, func(tx *gorm.DB, row brokercommands.Row) error {
		return persistPreparedCommand(ctx, tx, row, entry)
	})
	if err != nil {
		return "", err
	}
	return row.ID, nil
}

type durablePreparation struct {
	Request                 brokercommands.Request
	Prepared                brokercommands.PreparedCommand
	Identify, OperationType string
}
type durablePreparationHook func(durablePreparation) (string, error)

func persistPreparedCommand(ctx context.Context, tx *gorm.DB, row brokercommands.Row, entry durablePreparation) error {
	// Admission of a planned command uses the same authenticated command
	// permission; its plan is linked atomically by the command owner's hook.
	authorizationRow := row
	authorizationRow.Intent = manualCommandIntent
	if err := ValidateDurableCommandCaller(ctx, tx, authorizationRow); err != nil {
		return err
	}
	fingerprint, _, _, err := readCommandFingerprint(ctx, tx, row.TenantID, row.DeviceID, row.TargetDeviceID, entry.Prepared.Message.DeviceConfigID)
	if err != nil {
		return err
	}
	if fingerprint != entry.Prepared.ConfigurationSHA256 {
		return fmt.Errorf("%w: command configuration changed before durable acceptance", brokercommands.ErrFenced)
	}
	operationType, identify, data := entry.OperationType, entry.Identify, string(entry.Prepared.Message.Data)
	return tx.Create(&model.CommandSetLog{ID: row.ID, DeviceID: row.DeviceID, OperationType: &operationType, MessageID: &row.ID, Identify: &identify, Datum: &data, Status: stringPtr("0"), CreatedAt: row.CreatedAt}).Error
}

// ValidateDurableCommandSnapshot rechecks the prepared message fingerprint at
// dispatch time. A changed device/config/template/script fences the intent.
func ValidateDurableCommandSnapshot(ctx context.Context, tx *gorm.DB, row brokercommands.Row) error {
	return controladmission.ValidateDurableCommandSnapshot(ctx, tx, row)
}

func effectiveMappingVersion(version string) string {
	return controladmission.EffectiveMappingVersion(version)
}

func stringPtr(s string) *string { return &s }

func snapshotTopicPrefix(snapshot commandFingerprintSnapshot) string {
	return controladmission.SnapshotTopicPrefix(snapshot)
}
func transformDurableDownlinkData(data map[string]interface{}, snapshot commandFingerprintSnapshot, deviceType string) (map[string]interface{}, error) {
	return controladmission.TransformDurableDownlinkData(data, snapshot, deviceType)
}
