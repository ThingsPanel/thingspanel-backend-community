package controladmission

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"project/internal/brokercommands"
	bc "project/internal/brokercontract"
	"project/internal/brokermapper"
	"project/internal/brokerplugin"
	downlink "project/internal/downlink/message"
	"project/internal/model"
	processor "project/internal/processor/encode"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type CanonicalCommandRequest struct {
	AckTimeoutSeconds *int   `json:"ack_timeout_seconds,omitempty"`
	DeviceID          string `json:"device_id"`
	Identify          string `json:"identify"`
	Params            any    `json:"params,omitempty"`
	HasParams         bool   `json:"has_params"`
	ExpiresAt         *int64 `json:"expires_at,omitempty"`
}
type CommandDeviceSnapshot struct {
	ID              string  `json:"id"`
	TenantID        string  `json:"tenant_id"`
	IsEnabled       string  `json:"is_enabled"`
	ActivateFlag    string  `json:"activate_flag"`
	ParentID        *string `json:"parent_id,omitempty"`
	DeviceConfigID  *string `json:"device_config_id,omitempty"`
	DeviceNumber    string  `json:"device_number"`
	SubDeviceAddr   *string `json:"sub_device_addr,omitempty"`
	Protocol        *string `json:"protocol,omitempty"`
	AccessWay       *string `json:"access_way,omitempty"`
	ServiceAccessID *string `json:"service_access_id,omitempty"`
	DeviceType      string  `json:"device_type"`
}
type CommandConfigSnapshot struct {
	ID               string  `json:"id"`
	TenantID         string  `json:"tenant_id"`
	DeviceType       string  `json:"device_type"`
	DeviceTemplateID *string `json:"device_template_id,omitempty"`
	ProtocolType     *string `json:"protocol_type,omitempty"`
	ProtocolConfig   *string `json:"protocol_config,omitempty"`
	AdditionalInfo   *string `json:"additional_info,omitempty"`
	OtherConfig      *string `json:"other_config,omitempty"`
}
type CommandDefinitionSnapshot struct {
	ID               string  `json:"id"`
	DeviceTemplateID string  `json:"device_template_id"`
	DataIdentifier   string  `json:"data_identifier"`
	DataName         *string `json:"data_name,omitempty"`
	Params           *string `json:"params,omitempty"`
	AdditionalInfo   *string `json:"additional_info,omitempty"`
	TenantID         string  `json:"tenant_id"`
}
type CommandScriptSnapshot struct {
	ID             string  `json:"id"`
	DeviceConfigID string  `json:"device_config_id"`
	ScriptType     string  `json:"script_type"`
	EnableFlag     string  `json:"enable_flag"`
	Content        *string `json:"content,omitempty"`
}
type CommandFingerprintSnapshot struct {
	PluginPath     []CommandDeviceSnapshot     `json:"plugin_path,omitempty"`
	Plugin         *brokerplugin.Route         `json:"plugin,omitempty"`
	Devices        []CommandDeviceSnapshot     `json:"devices"`
	Configs        []CommandConfigSnapshot     `json:"configs"`
	Commands       []CommandDefinitionSnapshot `json:"commands"`
	Scripts        []CommandScriptSnapshot     `json:"scripts"`
	MappingVersion string                      `json:"mapping_version,omitempty"`
	Mappings       []brokermapper.Rule         `json:"mappings,omitempty"`
}

func DurableCommandExpiry(req *model.PutMessageForCommand, now time.Time) time.Time {
	if req.ExpiresAt != nil {
		return time.UnixMilli(*req.ExpiresAt)
	}
	return now.Add(30 * time.Second).UTC()
}
func CanonicalizeCommand(req *model.PutMessageForCommand, _ string) ([]byte, error) {
	// Route/ancestor/configuration snapshots are server-derived and must not
	// turn an unchanged client retry into another logical request.
	if req.AckTimeoutSeconds != nil && (*req.AckTimeoutSeconds < 1 || *req.AckTimeoutSeconds > 300) {
		return nil, errors.New("ack_timeout_seconds must be between 1 and 300")
	}
	canonical := CanonicalCommandRequest{AckTimeoutSeconds: req.AckTimeoutSeconds, DeviceID: req.DeviceID, Identify: req.Identify, ExpiresAt: req.ExpiresAt}
	if req.Value != nil && strings.TrimSpace(*req.Value) != "" {
		canonical.HasParams = true
		if err := bc.ValidateUniqueJSON([]byte(*req.Value)); err != nil {
			return nil, err
		}
		var params any
		decoder := json.NewDecoder(strings.NewReader(*req.Value))
		decoder.UseNumber()
		if err := decoder.Decode(&params); err != nil {
			return nil, err
		}
		if decoder.Decode(new(any)) != io.EOF {
			return nil, errors.New("trailing command parameters")
		}
		canonical.Params = params
	}
	return json.Marshal(canonical)
}
func ReadCommandFingerprint(ctx context.Context, tx *gorm.DB, tenant, logicalDeviceID, targetRootID, expectedConfigID string) (string, *model.DataScript, CommandFingerprintSnapshot, error) {
	return ReadDownlinkFingerprint(ctx, tx, tenant, logicalDeviceID, targetRootID, expectedConfigID, processor.ScriptTypeCommand)
}
func ReadDownlinkFingerprint(ctx context.Context, tx *gorm.DB, tenant, logicalDeviceID, targetRootID, expectedConfigID, scriptType string) (string, *model.DataScript, CommandFingerprintSnapshot, error) {
	if tx == nil || ctx == nil || tenant == "" || logicalDeviceID == "" || targetRootID == "" {
		return "", nil, CommandFingerprintSnapshot{}, errors.New("command fingerprint input is incomplete")
	}
	snapshot := CommandFingerprintSnapshot{}
	configsByID := make(map[string]model.DeviceConfig)
	currentID := logicalDeviceID
	visited := make(map[string]struct{}, 8)
	for depth := 0; depth < 8; depth++ {
		if _, exists := visited[currentID]; exists {
			return "", nil, CommandFingerprintSnapshot{}, fmt.Errorf("%w: device parent cycle", brokercommands.ErrRejected)
		}
		visited[currentID] = struct{}{}
		var device model.Device
		if err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "SHARE"}).Select("id, tenant_id, is_enabled, activate_flag, parent_id, device_config_id, device_number, sub_device_addr, protocol, access_way, service_access_id").Where("id = ? AND tenant_id = ?", currentID, tenant).Take(&device).Error; err != nil {
			return "", nil, CommandFingerprintSnapshot{}, err
		}
		if device.IsEnabled != "enabled" || device.ActivateFlag != "active" {
			return "", nil, CommandFingerprintSnapshot{}, fmt.Errorf("%w: device in command path is disabled", brokercommands.ErrRejected)
		}
		deviceType := "1"
		snapshot.Devices = append(snapshot.Devices, CommandDeviceSnapshot{
			ID: device.ID, TenantID: device.TenantID, IsEnabled: device.IsEnabled, ActivateFlag: device.ActivateFlag, ParentID: device.ParentID,
			DeviceConfigID: device.DeviceConfigID, DeviceNumber: device.DeviceNumber, SubDeviceAddr: device.SubDeviceAddr,
			Protocol: device.Protocol, AccessWay: device.AccessWay, ServiceAccessID: device.ServiceAccessID,
		})
		if device.DeviceConfigID != nil && *device.DeviceConfigID != "" {
			configID := *device.DeviceConfigID
			if _, ok := configsByID[configID]; !ok {
				var config model.DeviceConfig
				if err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "SHARE"}).Select("id, tenant_id, device_type, device_template_id, protocol_type, protocol_config, additional_info, other_config").Where("id = ? AND tenant_id = ?", configID, tenant).Take(&config).Error; err != nil {
					return "", nil, CommandFingerprintSnapshot{}, err
				}
				configsByID[configID] = config
			}
			deviceType = configsByID[configID].DeviceType
		}
		snapshot.Devices[len(snapshot.Devices)-1].DeviceType = deviceType
		if currentID == targetRootID {
			pluginRoute, routeErr := brokerplugin.Resolve(tx.WithContext(ctx), &device)
			if routeErr != nil {
				return "", nil, CommandFingerprintSnapshot{}, routeErr
			}
			snapshot.Plugin = pluginRoute
			if pluginRoute != nil && pluginRoute.ServiceType == 1 && deviceType != "1" {
				parent := device.ParentID
				seen := map[string]bool{device.ID: true}
				for parent != nil && *parent != "" {
					if len(snapshot.PluginPath) >= 7 || seen[*parent] {
						return "", nil, CommandFingerprintSnapshot{}, fmt.Errorf("%w: invalid plugin parent hierarchy", brokercommands.ErrRejected)
					}
					seen[*parent] = true
					var ancestor model.Device
					if err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "SHARE"}).Select("id, tenant_id, parent_id, sub_device_addr, device_number, is_enabled, activate_flag").Where("id=? AND tenant_id=?", *parent, tenant).Take(&ancestor).Error; err != nil {
						return "", nil, CommandFingerprintSnapshot{}, err
					}
					if ancestor.IsEnabled != "enabled" || ancestor.ActivateFlag != "active" {
						return "", nil, CommandFingerprintSnapshot{}, brokercommands.ErrRejected
					}
					snapshot.PluginPath = append(snapshot.PluginPath, CommandDeviceSnapshot{ID: ancestor.ID, TenantID: ancestor.TenantID, ParentID: ancestor.ParentID, SubDeviceAddr: ancestor.SubDeviceAddr, DeviceNumber: ancestor.DeviceNumber, IsEnabled: ancestor.IsEnabled, ActivateFlag: ancestor.ActivateFlag})
					parent = ancestor.ParentID
				}
			}
			if pluginRoute == nil && device.ParentID != nil && *device.ParentID != "" {
				return "", nil, CommandFingerprintSnapshot{}, fmt.Errorf("%w: command target is not a root device", brokercommands.ErrRejected)
			}
			if (device.DeviceConfigID != nil && *device.DeviceConfigID != expectedConfigID) || ((device.DeviceConfigID == nil || *device.DeviceConfigID == "") && expectedConfigID != "") {
				return "", nil, CommandFingerprintSnapshot{}, fmt.Errorf("%w: target configuration changed while preparing command", brokercommands.ErrFenced)
			}
			break
		}
		if device.ParentID == nil || *device.ParentID == "" {
			return "", nil, CommandFingerprintSnapshot{}, fmt.Errorf("%w: command target is not an ancestor", brokercommands.ErrRejected)
		}
		currentID = *device.ParentID
	}
	if len(snapshot.Devices) == 0 || snapshot.Devices[len(snapshot.Devices)-1].ID != targetRootID {
		return "", nil, CommandFingerprintSnapshot{}, fmt.Errorf("%w: command target ancestry exceeds eight levels", brokercommands.ErrRejected)
	}
	configIDs := make([]string, 0, len(configsByID))
	for id := range configsByID {
		configIDs = append(configIDs, id)
	}
	sort.Strings(configIDs)
	templateIDs := make([]string, 0, len(configIDs))
	for _, id := range configIDs {
		config := configsByID[id]
		snapshot.Configs = append(snapshot.Configs, CommandConfigSnapshot{
			ID: config.ID, TenantID: config.TenantID, DeviceType: config.DeviceType, DeviceTemplateID: config.DeviceTemplateID,
			ProtocolType: config.ProtocolType, ProtocolConfig: config.ProtocolConfig, AdditionalInfo: config.AdditionalInfo, OtherConfig: config.OtherConfig,
		})
		if config.DeviceTemplateID != nil && *config.DeviceTemplateID != "" {
			templateIDs = append(templateIDs, *config.DeviceTemplateID)
		}
	}
	// Freeze the target's immutable topic rules into the same command fingerprint
	// as device/config/script state. Mapping-enabled gateway/plugin paths remain
	// denied until their multi-device routing contract is explicitly certified.
	if len(snapshot.Devices) > 0 && snapshot.Devices[0].DeviceConfigID != nil && *snapshot.Devices[0].DeviceConfigID != "" {
		mapper := brokermapper.NewRepository(tx)
		mappingSnapshot, mapErr := mapper.CompileForDeviceConfig(ctx, tenant, *snapshot.Devices[0].DeviceConfigID)
		if mapErr != nil {
			if errors.Is(mapErr, brokermapper.ErrUnsupportedMapping) {
				return "", nil, CommandFingerprintSnapshot{}, fmt.Errorf("%w: %v", brokercommands.ErrRejected, mapErr)
			}
			return "", nil, CommandFingerprintSnapshot{}, mapErr
		}
		if mappingSnapshot.Version != "standard-v1" {
			if len(snapshot.Devices) != 1 || snapshot.Plugin != nil {
				return "", nil, CommandFingerprintSnapshot{}, fmt.Errorf("%w: custom mappings on gateway or plugin routes are not certified", brokercommands.ErrRejected)
			}
			snapshot.MappingVersion = mappingSnapshot.Version
			snapshot.Mappings = mappingSnapshot.Rules()
		}
	}
	// A mapping attached to another ancestor/config cannot be silently ignored.
	for _, configID := range configIDs {
		if len(snapshot.Devices) > 0 && snapshot.Devices[0].DeviceConfigID != nil && configID == *snapshot.Devices[0].DeviceConfigID {
			continue
		}
		var enabled bool
		if err := tx.WithContext(ctx).Raw(`SELECT EXISTS (SELECT 1 FROM device_topic_mappings WHERE device_config_id=? AND enabled=TRUE)`, configID).Scan(&enabled).Error; err != nil {
			return "", nil, CommandFingerprintSnapshot{}, err
		}
		if enabled {
			return "", nil, CommandFingerprintSnapshot{}, fmt.Errorf("%w: custom mapping on non-target config is not certified", brokercommands.ErrRejected)
		}
	}
	sort.Strings(templateIDs)
	for _, templateID := range templateIDs {
		var definitions []model.DeviceModelCommand
		if err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "SHARE"}).Select("id, device_template_id, data_identifier, data_name, params, additional_info, tenant_id").Where("device_template_id = ? AND tenant_id = ?", templateID, tenant).Order("id ASC").Find(&definitions).Error; err != nil {
			return "", nil, CommandFingerprintSnapshot{}, err
		}
		for _, definition := range definitions {
			snapshot.Commands = append(snapshot.Commands, CommandDefinitionSnapshot{
				ID: definition.ID, DeviceTemplateID: definition.DeviceTemplateID, DataIdentifier: definition.DataIdentifier,
				DataName: definition.DataName, Params: definition.Param, AdditionalInfo: definition.AdditionalInfo, TenantID: definition.TenantID,
			})
		}
	}
	rootDevice := snapshot.Devices[len(snapshot.Devices)-1]
	var scripts []model.DataScript
	if rootDevice.DeviceConfigID != nil && *rootDevice.DeviceConfigID != "" {
		if err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "SHARE"}).Select("id, device_config_id, script_type, enable_flag, content").Where("device_config_id = ? AND script_type = ?", *rootDevice.DeviceConfigID, scriptType).Order("id ASC").Find(&scripts).Error; err != nil {
			return "", nil, CommandFingerprintSnapshot{}, err
		}
	}
	var activeScript *model.DataScript
	for i := range scripts {
		script := &scripts[i]
		snapshot.Scripts = append(snapshot.Scripts, CommandScriptSnapshot{ID: script.ID, DeviceConfigID: script.DeviceConfigID, ScriptType: script.ScriptType, EnableFlag: script.EnableFlag, Content: script.Content})
		if script.EnableFlag != processor.EnableFlagEnabled {
			continue
		}
		if activeScript != nil {
			return "", nil, CommandFingerprintSnapshot{}, fmt.Errorf("%w: multiple enabled command scripts for target configuration", brokercommands.ErrRejected)
		}
		activeScript = script
	}
	if len(scripts) > 0 && activeScript == nil {
		return "", nil, CommandFingerprintSnapshot{}, fmt.Errorf("%w: command script is configured but disabled", brokercommands.ErrRejected)
	}
	encodedSnapshot, err := json.Marshal(snapshot)
	if err != nil {
		return "", nil, CommandFingerprintSnapshot{}, err
	}
	digest := sha256.Sum256(encodedSnapshot)
	return fmt.Sprintf("%x", digest[:]), activeScript, snapshot, nil
}
func TransformDurableCommandData(payload map[string]interface{}, path []CommandDeviceSnapshot, deviceType string) (map[string]interface{}, error) {
	if len(path) == 0 {
		return nil, errors.New("command device path is empty")
	}
	switch deviceType {
	case "3":
		logical := path[0]
		if logical.SubDeviceAddr == nil || *logical.SubDeviceAddr == "" || len(path) < 2 {
			return nil, fmt.Errorf("%w: child device address or parent is missing", brokercommands.ErrRejected)
		}
		var nested map[string]interface{} = map[string]interface{}{"sub_device_data": map[string]interface{}{*logical.SubDeviceAddr: payload}}
		for index := 1; index < len(path)-1; index++ {
			gateway := path[index]
			if gateway.SubDeviceAddr == nil || *gateway.SubDeviceAddr == "" {
				return nil, fmt.Errorf("%w: sub-gateway address is missing", brokercommands.ErrRejected)
			}
			nested = map[string]interface{}{"sub_gateway_data": map[string]interface{}{*gateway.SubDeviceAddr: nested}}
		}
		return nested, nil
	case "2":
		nested := map[string]interface{}{"gateway_data": payload}
		for index := 0; index < len(path)-1; index++ {
			gateway := path[index]
			if gateway.SubDeviceAddr == nil || *gateway.SubDeviceAddr == "" {
				return nil, fmt.Errorf("%w: sub-gateway address is missing", brokercommands.ErrRejected)
			}
			nested = map[string]interface{}{"sub_gateway_data": map[string]interface{}{*gateway.SubDeviceAddr: nested}}
		}
		return nested, nil
	default:
		if len(path) != 1 {
			return nil, fmt.Errorf("%w: direct device cannot have an MQTT parent", brokercommands.ErrRejected)
		}
		return payload, nil
	}
}
func ValidateDurableCommandSnapshot(ctx context.Context, tx *gorm.DB, row brokercommands.Row) error {
	if ctx == nil || tx == nil {
		return errors.New("durable command snapshot context is incomplete")
	}
	var prepared brokercommands.PreparedCommand
	if err := json.Unmarshal(row.Payload, &prepared); err != nil {
		return fmt.Errorf("decode prepared command receipt: %w", err)
	}
	if prepared.LegacyTelemetryID && prepared.Message.Type != downlink.MessageTypeTelemetry {
		return brokercommands.ErrRejected
	}
	if prepared.ConfigurationSHA256 == "" || len(prepared.Encoded) == 0 || len(prepared.Encoded) > brokercommands.MaxCommandPayload {
		return fmt.Errorf("%w: prepared command is incomplete", brokercommands.ErrRejected)
	}
	if strings.HasPrefix(row.Intent, "expected.") || strings.HasPrefix(row.Intent, "control.") || strings.HasPrefix(row.Intent, "native_automation.") {
		return ValidateExpectedDownlinkSnapshot(ctx, tx, row, prepared)
	}
	if prepared.Message.DeviceID != row.DeviceID || prepared.Message.Type != downlink.MessageTypeCommand || prepared.Message.Topic != "" {
		return fmt.Errorf("%w: prepared command routing fields are invalid", brokercommands.ErrRejected)
	}
	fingerprint, _, snapshot, err := ReadCommandFingerprint(ctx, tx, row.TenantID, row.DeviceID, row.TargetDeviceID, prepared.Message.DeviceConfigID)
	if err != nil {
		return err
	}
	if len(snapshot.Devices) == 0 {
		return fmt.Errorf("%w: prepared command target snapshot is empty", brokercommands.ErrRejected)
	}
	if snapshot.Plugin != nil && prepared.TransportRoute == nil {
		last := snapshot.Devices[len(snapshot.Devices)-1]
		if last.ParentID != nil && *last.ParentID != "" {
			return brokercommands.ErrFenced
		}
	}

	if prepared.Message.DeviceNumber == "" || prepared.Message.DeviceNumber != snapshot.Devices[len(snapshot.Devices)-1].DeviceNumber {
		return fmt.Errorf("%w: prepared command target device number is invalid", brokercommands.ErrRejected)
	}
	if prepared.Message.TopicPrefix != SnapshotTopicPrefix(snapshot) {
		return fmt.Errorf("%w: plugin socket changed after acceptance", brokercommands.ErrFenced)
	}
	if EffectiveMappingVersion(prepared.MappingVersion) != EffectiveMappingVersion(snapshot.MappingVersion) {
		return fmt.Errorf("%w: topic mapping changed after acceptance", brokercommands.ErrFenced)
	}
	if fingerprint != prepared.ConfigurationSHA256 {
		return fmt.Errorf("%w: command configuration changed after acceptance", brokercommands.ErrFenced)
	}
	return nil
}
func EffectiveMappingVersion(version string) string {
	if version == "" {
		return "standard-v1"
	}
	return version
}
func SnapshotTopicPrefix(snapshot CommandFingerprintSnapshot) string {
	if snapshot.Plugin != nil {
		return snapshot.Plugin.TopicPrefix
	}
	return ""
}
func TransformDurableDownlinkData(data map[string]interface{}, snapshot CommandFingerprintSnapshot, deviceType string) (map[string]interface{}, error) {
	if snapshot.Plugin != nil {
		if snapshot.Plugin.ServiceType == 2 {
			return data, nil
		}
		path := append(append([]CommandDeviceSnapshot(nil), snapshot.Devices...), snapshot.PluginPath...)
		return TransformDurableCommandData(data, path, deviceType)
	}
	return TransformDurableCommandData(data, snapshot.Devices, deviceType)
}
