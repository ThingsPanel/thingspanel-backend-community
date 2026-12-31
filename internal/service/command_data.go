package service

import (
	"github.com/ThingsPanel/thingspanel-common-components/pkg/devicecommand"

	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/go-basic/uuid"
	"github.com/sirupsen/logrus"
	"gorm.io/gorm"
	"project/initialize"
	"project/internal/brokercommands"
	"project/internal/dal"
	"project/internal/downlink"
	"project/internal/model"
	query "project/internal/query"
	"project/pkg/common"
	"project/pkg/constant"
	"project/pkg/errcode"
	"project/pkg/global"
	"strconv"
	"strings"
)

type commandAuthorizationKey struct{}

type CommandData struct{}

func (c *CommandData) CommandPutMessage(ctx context.Context, operatorID string, putMessageReq *model.PutMessageForCommand, operationType string) error {
	_, err := c.commandPutMessageWithResult(ctx, operatorID, putMessageReq, operationType, "", false)
	return err
}

// CommandPutMessageWithResult 接受命令并返回可用于查询回执的 message_id。
func (c *CommandData) CommandPutMessageWithResult(ctx context.Context, operatorID string, putMessageReq *model.PutMessageForCommand, operationType, tenantID string, authorization ...string) (string, error) {
	if len(authorization) > 0 {
		ctx = context.WithValue(ctx, commandAuthorizationKey{}, authorization[0])
	}
	return c.commandPutMessageWithResult(ctx, operatorID, putMessageReq, operationType, tenantID, true)
}

func (c *CommandData) commandPutMessageWithResult(ctx context.Context, operatorID string, putMessageReq *model.PutMessageForCommand, operationType, tenantID string, enforceTenant bool, hooks ...durablePreparationHook) (string, error) {
	if putMessageReq == nil {
		return "", errcode.NewWithMessage(errcode.CodeParamError, "command request is required")
	}
	if enforceTenant && putMessageReq.IdempotencyKey != "" && len(hooks) == 0 {
		caller, intent, err := durableCommandIdentity(operationType, operatorID)
		if err != nil {
			return "", err
		}
		if err := ValidateDurableCommandCaller(ctx, global.DB, brokercommands.Row{TenantID: tenantID, CallerID: caller, Intent: intent}); err != nil {
			return "", err
		}
		canonical, err := canonicalizeCommand(putMessageReq, "")
		if err != nil {
			return "", err
		}
		store := brokercommands.New(global.DB)
		row, found, err := store.FindIdempotent(ctx, tenantID, caller, intent, putMessageReq.IdempotencyKey, canonical)
		if err != nil {
			return "", err
		}
		if found {
			return row.ID, nil
		}
	}
	// 1. 获取设备信息
	// Downlink routing needs the current access_way and service_access_id relation;
	// Redis device cache entries may not contain those database fields.
	device, err := dal.GetDeviceByID(putMessageReq.DeviceID)
	if err != nil {
		return "", fmt.Errorf("failed to load device from database: %w", err)
	}
	if enforceTenant && device.TenantID != tenantID {
		return "", errcode.NewWithMessage(errcode.CodeParamError, "device not found")
	}
	// Plan preparation hooks already validate BrokerSemanticEvidence before reaching
	// this owner. Ordinary and legacy internal entrypoints must validate here.
	if len(hooks) == 0 && device.DeviceConfigID != nil && *device.DeviceConfigID != "" {
		config, err := dal.GetDeviceConfigByIDForTenant(ctx, *device.DeviceConfigID, device.TenantID)
		if err != nil {
			return "", err
		}
		if hasNativeDeviceConfigBinding(config) {
			authorization, _ := ctx.Value(commandAuthorizationKey{}).(string)
			if err := validateNativeDeviceCommand(ctx, authorization, config, putMessageReq.Identify, putMessageReq.Value); err != nil {
				return "", errcode.NewWithMessage(errcode.CodeParamError, "invalid native command: "+err.Error())
			}
		}
	}
	// 2. 使用完整 UUID 作为 message_id，避免短 ID 碰撞导致回执关联错误
	messageId := uuid.New()

	// 3. 获取设备类型和协议类型
	serviceRoute, err := resolveServiceDownlinkRoute(device)
	if err != nil {
		return "", err
	}
	isService := serviceRoute.IsService
	var deviceType string
	var protocolType string
	if !isService && device.DeviceConfigID != nil && *device.DeviceConfigID != "" {
		deviceConfig, err := dal.GetDeviceConfigByID(*device.DeviceConfigID)
		if err != nil {
			return "", fmt.Errorf("failed to get device config: %w", err)
		}
		deviceType = deviceConfig.DeviceType
		if deviceConfig.ProtocolType != nil {
			protocolType = *deviceConfig.ProtocolType
		} else {
			protocolType = "MQTT" // 默认为MQTT
		}
	} else {
		protocolType = "MQTT" // 无配置时默认为MQTT
		deviceType = "1"      // 默认为直连设备
	}

	// 4. 构造命令数据
	commandData, err := buildCommandData(putMessageReq.Identify, putMessageReq.Value)
	if err != nil {
		return "", errcode.NewWithMessage(errcode.CodeParamError, "value is not a valid JSON")
	}

	jsonData, err := json.Marshal(commandData)
	if err != nil {
		return "", errcode.NewWithMessage(errcode.CodeParamError, "command data is not a valid JSON")
	}

	// 6. 处理网关层级，获取目标设备信息
	targetDevice, targetDeviceNumber, topicPrefix := device, device.DeviceNumber, serviceRoute.TopicPrefix
	if isService {
		targetDeviceNumber = serviceRoute.DeviceNumber
	}
	if !isService {
		targetDevice, targetDeviceNumber, topicPrefix, err = c.resolveDeviceInfo(device, deviceType, protocolType)
	}
	if err != nil {
		return "", err
	}

	// 7. Build the downlink before persisting it. ingress_v1 stores this exact
	// logical request and command log together; the dispatcher later replaces
	// MessageID with the durable row ID before publishing.
	msg := &downlink.Message{
		DeviceID:       device.ID,                         // 原始设备ID（用于日志关联）
		DeviceNumber:   targetDeviceNumber,                // 目标设备编号
		DeviceType:     deviceType,                        // 设备类型
		DeviceConfigID: c.getDeviceConfigID(targetDevice), // 使用顶层网关的配置ID（用于脚本编码）
		Type:           downlink.MessageTypeCommand,
		Data:           jsonData,
		Topic:          "",          // 不再传Topic，由Adapter构造
		TopicPrefix:    topicPrefix, // 协议插件前缀
		MessageID:      messageId,
	}
	return c.submitDurableCommand(ctx, operatorID, tenantID, putMessageReq, operationType, device, targetDevice, msg, deviceType, commandData, hooks...)
}

// GetCommandStatus 按租户查询单条命令状态；不存在或不属于该租户统一返回 not_found。
func (*CommandData) GetCommandStatus(ctx context.Context, messageID, tenantID string) (*model.CommandStatusResponse, error) {
	store := brokercommands.New(global.DB)
	row, err := store.GetScoped(ctx, tenantID, messageID)
	if errors.Is(err, brokercommands.ErrNotFound) {
		return &model.CommandStatusResponse{MessageID: messageID, Status: "not_found"}, nil
	}
	if err != nil {
		return nil, errcode.WithData(errcode.CodeDBError, map[string]interface{}{"sql_error": err.Error()})
	}
	response := &model.CommandStatusResponse{DeviceID: row.DeviceID, MessageID: row.ID, Status: row.State, CreatedAt: row.CreatedAt}
	if row.Intent == "expected.command" {
		response.ExpectedID = row.IdempotencyKey
	}
	if row.LastError != "" {
		response.ErrorMessage = &row.LastError
	}
	return response, nil
}

func buildCommandData(identify string, value *string) (map[string]interface{}, error) {
	commandData := map[string]interface{}{"method": identify}
	if value == nil {
		return commandData, nil
	}
	valueStr := strings.TrimSpace(*value)
	if valueStr == "" {
		return commandData, nil
	}
	if !json.Valid([]byte(valueStr)) {
		return nil, fmt.Errorf("value is not a valid JSON")
	}
	commandData["params"] = json.RawMessage(valueStr)
	return commandData, nil
}

// resolveDeviceInfo 处理多层网关，返回目标设备、目标设备编号和Topic前缀
func (c *CommandData) resolveDeviceInfo(device *model.Device, deviceType, protocolType string) (*model.Device, string, string, error) {
	return commandRouter().Resolve(commandRoutingNode(device), deviceType, protocolType)
}

func commandRoutingNode(d *model.Device) devicecommand.Target[*model.Device] {
	return devicecommand.Target[*model.Device]{Device: d, Number: d.DeviceNumber, ParentID: d.ParentID, ConfigID: d.DeviceConfigID}
}

func commandRouter() devicecommand.Router[*model.Device] {
	return devicecommand.Router[*model.Device]{
		Parent: func(id string) (devicecommand.Target[*model.Device], error) {
			d, err := initialize.GetDeviceCacheById(id)
			if err != nil {
				return devicecommand.Target[*model.Device]{}, err
			}
			return commandRoutingNode(d), nil
		},
		Gateway: func(id string) (bool, error) {
			config, err := dal.GetDeviceConfigByID(id)
			if err != nil {
				return false, err
			}
			return config.DeviceType == strconv.Itoa(constant.GATEWAY_DEVICE), nil
		},
		Prefix: func(id string) string {
			prefix, err := dal.GetServicePluginSubTopicPrefixByDeviceConfigID(id)
			if err != nil {
				logrus.WithError(err).Warn("failed to get sub topic prefix from service_plugins")
			}
			return prefix
		},
	}
}

// getDeviceConfigID 获取设备配置ID
func (c *CommandData) getDeviceConfigID(device *model.Device) string {
	if device.DeviceConfigID == nil {
		return ""
	}
	return *device.DeviceConfigID
}

// GetCommonList returns the commands available to a device in the caller's tenant.
func (*CommandData) GetCommonList(ctx context.Context, id, tenantID, communityAuthorization string) ([]model.GetCommandListRes, error) {
	list := make([]model.GetCommandListRes, 0)

	deviceInfo, err := dal.DeviceQuery{}.First(ctx, query.Device.ID.Eq(id), query.Device.TenantID.Eq(tenantID))
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return list, errcode.NewWithMessage(errcode.CodeOpDenied, "device not found")
		}
		logrus.Error(ctx, "[GetCommonList]device failed:", err)
		return list, errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"sql_error": err.Error(),
		})
	}

	if deviceInfo.DeviceConfigID == nil || common.CheckEmpty(*deviceInfo.DeviceConfigID) {
		logrus.Debug("device.device_config_id is empty")
		return list, nil
	}

	deviceConfigsInfo, err := dal.GetDeviceConfigByIDForTenant(ctx, *deviceInfo.DeviceConfigID, tenantID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return list, errcode.NewWithMessage(errcode.CodeOpDenied, "device config not found")
		}
		logrus.Debug(ctx, "[GetCommonList]device_configs failed:", err)
		return list, errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"sql_error": err.Error(),
		})
	}

	if hasNativeDeviceConfigBinding(deviceConfigsInfo) {
		return nativeDeviceCommands(ctx, communityAuthorization, deviceConfigsInfo)
	}

	if deviceConfigsInfo.DeviceTemplateID == nil || common.CheckEmpty(*deviceConfigsInfo.DeviceTemplateID) {
		logrus.Debug("device_configs.device_template_id is empty")
		return list, nil
	}
	// A device config must not grant access to a legacy template owned by another tenant.
	_, err = query.DeviceTemplate.WithContext(ctx).
		Where(query.DeviceTemplate.ID.Eq(*deviceConfigsInfo.DeviceTemplateID), query.DeviceTemplate.TenantID.Eq(tenantID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return list, errcode.NewWithMessage(errcode.CodeOpDenied, "device template not found")
		}
		return list, errcode.WithData(errcode.CodeDBError, map[string]interface{}{"sql_error": err.Error()})
	}

	commandList, err := dal.DeviceModelCommandsQuery{}.Find(ctx,
		query.DeviceModelCommand.DeviceTemplateID.Eq(*deviceConfigsInfo.DeviceTemplateID),
		query.DeviceModelCommand.TenantID.Eq(tenantID),
	)
	if err != nil {
		logrus.Error(ctx, "[GetCommonList]device_model_command failed:", err)
		return list, errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"sql_error": err.Error(),
		})
	}

	for _, info := range commandList {
		commandRes := model.GetCommandListRes{
			Identifier: info.DataIdentifier,
		}
		if info.DataName != nil {
			commandRes.Name = *info.DataName
		}
		if info.Param != nil {
			commandRes.Params = *info.Param
		}
		if info.Description != nil {
			commandRes.Description = *info.Description
		}
		list = append(list, commandRes)
	}

	return list, err
}

// findTopLevelGatewayForCommand 递归查找顶层网关（保留原有方法）
func findTopLevelGatewayForCommand(deviceInfo *model.Device, deviceType string) (*model.Device, error) {
	root, err := commandRouter().TopGateway(commandRoutingNode(deviceInfo), deviceType)
	if err != nil {
		return nil, err
	}
	return root.Device, nil
}

func (c *CommandData) GetCommandSetLogsDataListByPage(req model.GetCommandSetLogsListByPageReq) (map[string]interface{}, error) {
	// 查询日志列表
	logs, total, err := dal.GetCommandSetLogsByPage(&req)
	if err != nil {
		return nil, errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"sql_error": err.Error(),
		})
	}

	return map[string]interface{}{
		"list":  logs,
		"total": total,
	}, nil
}
