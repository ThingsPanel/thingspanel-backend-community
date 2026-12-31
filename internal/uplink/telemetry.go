package uplink

import (
	frameid "github.com/ThingsPanel/thingspanel-common-components/pkg/telemetry"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/google/uuid"
	"project/initialize"
	"project/internal/algorithm"
	"project/internal/brokercontract"
	"project/internal/dal"
	"project/internal/diagnostics"
	"project/internal/model"
	"project/internal/processor"
	"project/internal/service"
	"project/internal/storage"
	"project/pkg/global"

	"github.com/sirupsen/logrus"
)

// TelemetryUplink 遥测数据流处理器
type TelemetryUplink struct {
	// 依赖注入
	processor        processor.DataProcessor
	storageInput     chan<- *storage.Message // 只写 channel
	heartbeatService *service.HeartbeatService
	logger           *logrus.Logger

	// 运行状态
	ctx    context.Context
	cancel context.CancelFunc
}

// TelemetryUplinkConfig 遥测流程配置
type TelemetryUplinkConfig struct {
	Processor        processor.DataProcessor
	StorageInput     chan<- *storage.Message // 只写 channel
	HeartbeatService *service.HeartbeatService
	Logger           *logrus.Logger
}

// NewTelemetryUplink 创建遥测数据流处理器
func NewTelemetryUplink(config TelemetryUplinkConfig) *TelemetryUplink {
	ctx, cancel := context.WithCancel(context.Background())

	if config.Logger == nil {
		config.Logger = logrus.StandardLogger()
	}

	return &TelemetryUplink{
		processor:        config.Processor,
		storageInput:     config.StorageInput,
		heartbeatService: config.HeartbeatService,
		logger:           config.Logger,
		ctx:              ctx,
		cancel:           cancel,
	}
}

// DeviceMessage 设备消息（避免循环导入，在 flow 包内定义）
type DeviceMessage struct {
	CommitResult chan<- error `json:"-"`
	Type         string
	DeviceID     string
	TenantID     string
	Timestamp    int64
	Payload      []byte
	Metadata     map[string]interface{}
}

// GetMetadata 获取元数据
func (m *DeviceMessage) GetMetadata(key string) (interface{}, bool) {
	if m.Metadata == nil {
		return nil, false
	}
	val, ok := m.Metadata[key]
	return val, ok
}

// Start 启动遥测数据流处理
func (f *TelemetryUplink) Start(messageChan <-chan *DeviceMessage) {
	f.logger.Info("TelemetryUplink started")

	go func() {
		for {
			select {
			case msg, ok := <-messageChan:
				if !ok {
					f.logger.Info("TelemetryUplink message channel closed")
					return
				}
				f.processMessage(msg)

			case <-f.ctx.Done():
				f.logger.Info("TelemetryUplink stopped")
				return
			}
		}
	}()
}

// Stop 停止遥测数据流处理
func (f *TelemetryUplink) Stop() {
	f.cancel()
}

// processMessage 处理单条遥测消息
func (f *TelemetryUplink) processMessage(msg *DeviceMessage) {
	if msg.CommitResult != nil {
		defer func() {
			if msg.CommitResult != nil {
				msg.CommitResult <- fmt.Errorf("trusted telemetry not handed to storage")
			}
		}()
	}
	trusted, transportDeviceID, _, _, _, trustErr := trustedTelemetryMetadata(msg)
	if trustErr != nil {
		f.logger.WithError(trustErr).Error("Invalid trusted telemetry transport metadata")
		return
	}
	// 从 metadata 获取设备ID
	deviceIDObj, ok := msg.GetMetadata("device_id")
	if !ok {
		f.logger.Error("Device ID not found in message metadata")
		return
	}
	deviceID, ok := deviceIDObj.(string)
	if !ok {
		f.logger.Error("Invalid device ID type in metadata")
		return
	}
	if trusted && (deviceID != transportDeviceID || msg.DeviceID != transportDeviceID || msg.TenantID == "") {
		f.logger.Error("Trusted telemetry identity does not match message scope")
		return
	}

	// 从缓存获取设备信息
	device, err := initialize.GetDeviceCacheById(deviceID)
	if err != nil {
		f.logger.WithFields(logrus.Fields{
			"device_id": deviceID,
			"error":     err,
		}).Error("Failed to get device from cache")
		return
	}
	if trusted && device.TenantID != msg.TenantID {
		f.logger.Error("Trusted telemetry tenant does not match cached device")
		return
	}

	// 1. 数据脚本处理（如果配置了）
	processedPayload, decodeOutput, err := decodeTelemetryPayload(f.ctx, f.processor, device.DeviceConfigID, msg.Payload, msg.Timestamp)
	if err != nil {
		// 记录诊断：processor 解码失败
		diagnostics.GetInstance().RecordUplinkFailed(device.ID, diagnostics.StageProcessor, fmt.Sprintf("解码失败：%v", err))
		f.logger.WithFields(logrus.Fields{
			"device_id": device.ID,
			"error":     err,
		}).Error("Processor decode failed, terminate processing")
		return
	}
	if decodeOutput != nil && !decodeOutput.Success {
		// 记录诊断：processor 执行失败
		errMsg := "执行失败"
		if decodeOutput.Error != nil {
			errMsg = fmt.Sprintf("执行失败：%v", decodeOutput.Error)
		}
		diagnostics.GetInstance().RecordUplinkFailed(device.ID, diagnostics.StageProcessor, errMsg)
		f.logger.WithFields(logrus.Fields{
			"device_id": device.ID,
			"error":     decodeOutput.Error,
		}).Error("Processor execution failed, terminate processing")
		return
	}

	// 2. 根据消息类型判断是否为网关消息
	// 使用 Type 字段而不是解析 Payload,支持协议无关的判断
	if msg.Type == "gateway_telemetry" {
		f.processGatewayMessage(device, processedPayload, msg)
	} else {
		// 直连设备消息
		f.processDirectDeviceMessage(device, processedPayload, msg)
	}
}

// trustedTelemetryMetadata recognizes only the exact ingress_v1 marker. A
// malformed marker or any missing trusted scope field is rejected before the
// device cache or legacy heartbeat/automation paths are reached.
func trustedTelemetryMetadata(msg *DeviceMessage) (bool, string, string, uint64, time.Time, error) {
	if msg == nil {
		return false, "", "", 0, time.Time{}, fmt.Errorf("nil telemetry message")
	}
	value, exists := msg.GetMetadata("transport_profile")
	if !exists {
		return false, "", "", 0, time.Time{}, nil
	}
	profile, ok := value.(string)
	if !ok {
		return false, "", "", 0, time.Time{}, fmt.Errorf("transport profile must be a string")
	}
	if profile != "ingress_v1" {
		return false, "", "", 0, time.Time{}, nil
	}
	deviceValue, ok := msg.GetMetadata("device_id")
	deviceID, validDevice := deviceValue.(string)
	if !ok || !validDevice || strings.TrimSpace(deviceID) == "" {
		return false, "", "", 0, time.Time{}, fmt.Errorf("trusted device id missing or invalid")
	}
	cellValue, ok := msg.GetMetadata("broker_cell")
	cell, validCell := cellValue.(string)
	if !ok || !validCell || strings.TrimSpace(cell) == "" {
		return false, "", "", 0, time.Time{}, fmt.Errorf("trusted broker cell missing or invalid")
	}
	epochValue, ok := msg.GetMetadata("route_epoch")
	epoch, validEpoch := strictTelemetryEpoch(epochValue)
	if !ok || !validEpoch || epoch == 0 {
		return false, "", "", 0, time.Time{}, fmt.Errorf("trusted route epoch missing or invalid")
	}
	if msg.Timestamp <= 0 {
		return false, "", "", 0, time.Time{}, fmt.Errorf("trusted observation timestamp missing or invalid")
	}
	return true, deviceID, cell, epoch, time.UnixMilli(msg.Timestamp).UTC(), nil
}

func strictTelemetryEpoch(value interface{}) (uint64, bool) {
	switch n := value.(type) {
	case uint64:
		return n, true
	case uint:
		return uint64(n), true
	case uint32:
		return uint64(n), true
	case int:
		if n >= 0 {
			return uint64(n), true
		}
	case int64:
		if n >= 0 {
			return uint64(n), true
		}
	case int32:
		if n >= 0 {
			return uint64(n), true
		}
	case json.Number:
		v, err := n.Int64()
		if err == nil && v >= 0 {
			return uint64(v), true
		}
	case float64:
		if n >= 0 && n <= math.MaxInt64 && math.Trunc(n) == n && n <= 9007199254740991 {
			return uint64(n), true
		}
	case string:
		// Strings are deliberately rejected: JSON transport epochs are numeric.
	}
	return 0, false
}

// decodeTelemetryPayload runs the device-config script only when a configuration
// is bound. Unconfigured native devices already publish platform telemetry JSON;
// their payload must pass through unchanged and must not require a processor.
func decodeTelemetryPayload(ctx context.Context, dataProcessor processor.DataProcessor, deviceConfigID *string, rawData []byte, timestamp int64) ([]byte, *processor.DecodeOutput, error) {
	if deviceConfigID == nil || *deviceConfigID == "" {
		return rawData, nil, nil
	}
	output, err := dataProcessor.Decode(ctx, &processor.DecodeInput{
		DeviceConfigID: *deviceConfigID,
		Type:           processor.DataTypeTelemetry,
		RawData:        rawData,
		Timestamp:      timestamp,
	})
	if err != nil {
		return nil, output, err
	}
	if output == nil {
		return nil, nil, fmt.Errorf("processor returned no telemetry output")
	}
	return output.Data, output, nil
}

// processGatewayMessage 处理网关消息（拆分后递归处理）
func (f *TelemetryUplink) processGatewayMessage(device *model.Device, payload []byte, originalMsg *DeviceMessage) {
	var gatewayMsg model.GatewayPublish
	if err := json.Unmarshal(payload, &gatewayMsg); err != nil {
		// 记录诊断：网关消息格式错误
		diagnostics.GetInstance().RecordUplinkFailed(device.ID, diagnostics.StageProcessor, fmt.Sprintf("网关消息格式错误：%v", err))
		f.logger.WithFields(logrus.Fields{
			"device_id": device.ID,
			"error":     err,
		}).Error("Failed to unmarshal gateway message")
		return
	}

	// 处理网关自身数据
	if gatewayMsg.GatewayData != nil {
		gatewayData, _ := json.Marshal(gatewayMsg.GatewayData)
		f.processDirectDeviceMessage(device, gatewayData, originalMsg)
	}

	// 处理子设备数据
	if gatewayMsg.SubDeviceData != nil {
		f.processSubDevices(device.ID, *gatewayMsg.SubDeviceData, originalMsg)
	}

	// 处理子网关数据（递归）
	if gatewayMsg.SubGatewayData != nil {
		f.processSubGateways(device.ID, *gatewayMsg.SubGatewayData, originalMsg, 1)
	}
}

// processSubDevices 处理子设备数据
// subDeviceData: map[设备地址]设备数据
func (f *TelemetryUplink) processSubDevices(parentID string, subDeviceData map[string]map[string]interface{}, originalMsg *DeviceMessage) {
	if len(subDeviceData) == 0 {
		return
	}

	// 获取所有子设备地址
	var subDeviceAddrs []string
	for addr := range subDeviceData {
		subDeviceAddrs = append(subDeviceAddrs, addr)
	}

	// 批量查询子设备信息
	subDevices, err := dal.GetDeviceBySubDeviceAddress(subDeviceAddrs, parentID)
	if err != nil {
		f.logger.WithFields(logrus.Fields{
			"parent_id": parentID,
			"error":     err,
		}).Error("Failed to get sub devices")
		return
	}

	// 处理每个子设备
	for addr, data := range subDeviceData {
		subDevice, ok := subDevices[addr]
		if !ok {
			f.logger.WithFields(logrus.Fields{
				"parent_id":   parentID,
				"device_addr": addr,
			}).Warn("Sub device not found")
			continue
		}

		subDeviceData, _ := json.Marshal(data)
		f.processDirectDeviceMessage(subDevice, subDeviceData, originalMsg)
	}
}

// processSubGateways 处理子网关数据（递归，最多5层）
func (f *TelemetryUplink) processSubGateways(parentID string, subGatewayData map[string]*model.GatewayPublish, originalMsg *DeviceMessage, depth int) {
	if depth > 5 {
		f.logger.Warn("Maximum gateway depth (5) exceeded")
		return
	}

	if len(subGatewayData) == 0 {
		return
	}

	// 获取所有子网关地址
	var subGatewayAddrs []string
	for addr := range subGatewayData {
		subGatewayAddrs = append(subGatewayAddrs, addr)
	}

	// 批量查询子网关信息
	subGateways, err := dal.GetDeviceBySubDeviceAddress(subGatewayAddrs, parentID)
	if err != nil {
		f.logger.WithFields(logrus.Fields{
			"parent_id": parentID,
			"error":     err,
		}).Error("Failed to get sub gateways")
		return
	}

	// 处理每个子网关
	for addr, gatewayMsg := range subGatewayData {
		subGateway, ok := subGateways[addr]
		if !ok {
			f.logger.WithFields(logrus.Fields{
				"parent_id":    parentID,
				"gateway_addr": addr,
			}).Warn("Sub gateway not found")
			continue
		}

		// 处理子网关自身数据
		if gatewayMsg.GatewayData != nil {
			gatewayData, _ := json.Marshal(gatewayMsg.GatewayData)
			f.processDirectDeviceMessage(subGateway, gatewayData, originalMsg)
		}

		// 处理子网关的子设备
		if gatewayMsg.SubDeviceData != nil {
			f.processSubDevices(subGateway.ID, *gatewayMsg.SubDeviceData, originalMsg)
		}

		// 递归处理更深层的子网关
		if gatewayMsg.SubGatewayData != nil {
			f.processSubGateways(subGateway.ID, *gatewayMsg.SubGatewayData, originalMsg, depth+1)
		}
	}
}

// processDirectDeviceMessage 处理单个设备的遥测数据
func (f *TelemetryUplink) processDirectDeviceMessage(device *model.Device, payload []byte, originalMsg *DeviceMessage) {
	trusted, transportDeviceID, brokerCell, routeEpoch, observedAt, trustErr := trustedTelemetryMetadata(originalMsg)
	if trustErr != nil {
		f.logger.WithError(trustErr).Error("Invalid trusted telemetry transport metadata")
		return
	}
	if trusted && (transportDeviceID != originalMsg.DeviceID || device.TenantID != originalMsg.TenantID) {
		f.logger.Error("Trusted telemetry identity does not match logical device scope")
		return
	}
	// Legacy heartbeat remains the owner only for the legacy input profile.
	if !trusted {
		f.refreshHeartbeat(device)
	}

	// 2. 数据转发（同步执行）
	// if err := publish.ForwardTelemetryMessage(device.ID, payload); err != nil {
	// 	f.logger.WithFields(logrus.Fields{
	// 		"device_id": device.ID,
	// 		"error":     err,
	// 	}).Error("Telemetry forward failed")
	// 	// 转发失败不影响后续流程
	// }

	// 3. 数据转换（map → []TelemetryDataPoint）
	// 注意：convertToTelemetryPoints 现在会自动包装非 JSON 数据，不会返回错误
	telemetryPoints, triggerParam, triggerValues, _ := f.convertToTelemetryPoints(payload, device)

	// Trusted messages are evaluated only after fencing and receipt deduplication.
	if !trusted {
		derived, err := algorithm.Process(global.DB, device.TenantID, device.ID, triggerValues)
		if err != nil {
			f.logger.WithError(err).Warn("Algorithm evaluation skipped")
		}
		for k, v := range derived {
			telemetryPoints = append(telemetryPoints, storage.TelemetryDataPoint{Key: k, Value: v})
			triggerParam = append(triggerParam, k)
			triggerValues[k] = v
		}
	}
	// 4. 发送到 Storage（同步发送到 channel）
	// 计数调整：uplink 统计按点位计数，由 uplink 层在解析到点位后逐点上报。
	diagnostics.GetInstance().RecordUplinkPoints(device.ID, len(telemetryPoints))

	stored := &storage.Message{
		DeviceID:  device.ID,
		TenantID:  device.TenantID,
		DataType:  storage.DataTypeTelemetry,
		Timestamp: time.Now().UnixMilli(),
		Data:      telemetryPoints,
	}
	if trusted {
		stored.CommitResult = originalMsg.CommitResult
		stored.Timestamp = observedAt.UnixMilli()
		stored.BrokerRoute = &storage.TrustedTelemetryRoute{ReceiptID: uuid.NewString(), TransportDeviceID: transportDeviceID, BrokerCell: brokerCell, RouteEpoch: routeEpoch, ObservedAt: observedAt}
		if value, exists := originalMsg.GetMetadata("delegated_route"); exists {
			proof, err := brokercontract.ParseDelegation(value)
			if err != nil || proof.TargetDeviceID != originalMsg.DeviceID || proof.TargetRouteEpoch != routeEpoch || proof.BrokerCell != brokerCell || proof.ObservedAt.UnixMilli() != observedAt.UnixMilli() {
				f.logger.Error("Invalid delegated telemetry scope")
				return
			}
			stored.BrokerRoute.Delegation = proof
			stored.BrokerRoute.TransportDeviceID = proof.TransportDeviceID
			stored.BrokerRoute.RouteEpoch = proof.TransportRouteEpoch
		}

		if value, exists := originalMsg.GetMetadata("ingestion_id"); exists {
			ingestionID, ok := value.(string)
			if !ok || ingestionID == "" || len(ingestionID) > 128 || strings.TrimSpace(ingestionID) != ingestionID {
				f.logger.Error("Invalid trusted telemetry ingestion identity")
				return
			}
			stored.BrokerRoute.ReceiptID = uuid.NewSHA1(uuid.NameSpaceOID, []byte("broker-telemetry-v1\x00"+device.TenantID+"\x00"+device.ID+"\x00"+brokerCell+"\x00"+ingestionID)).String()
		}
		if frame, ok := originalMsg.Metadata["gateway_frame"].(*frameid.GatewayFrame); ok {
			stored.BrokerRoute.Frame = frame
			if frame.HasSourceEvent() {
				key := frame.Key()
				stored.BrokerRoute.ReceiptID = uuid.NewSHA1(uuid.NameSpaceOID, append(key[:], device.ID...)).String()
			}
		}
		stored.AfterCommit = func() {
			if global.REDIS != nil {
				f.checkAndPublishToWS(device.ID, device.TenantID, triggerValues)
			}
		}
	}
	select {
	case f.storageInput <- stored:
		if stored.CommitResult != nil {
			originalMsg.CommitResult = nil
		}
	case <-f.ctx.Done():
		return
	}

	if trusted {
		return
	}
	// Legacy WebSocket/scene behavior is intentionally unchanged.
	go f.checkAndPublishToWS(device.ID, device.TenantID, triggerValues)

	// 6. 场景联动（异步）
	go func() {
		err := DispatchAutomation(device, service.AutomateFromExt{
			TriggerParamType: model.TRIGGER_PARAM_TYPE_TEL,
			TriggerParam:     triggerParam,
			TriggerValues:    triggerValues,
		})
		if err != nil {
			f.logger.WithFields(logrus.Fields{
				"device_id": device.ID,
				"error":     err,
			}).Error("Automation execute failed")
		}
	}()
}

// convertToTelemetryPoints 将 JSON 数据转换为 TelemetryDataPoint 列表
// 返回: (telemetryPoints, triggerParam, triggerValues, error)
func (f *TelemetryUplink) convertToTelemetryPoints(payload []byte, device *model.Device) ([]storage.TelemetryDataPoint, []string, map[string]interface{}, error) {
	// 解析 JSON
	var dataMap map[string]interface{}
	if err := json.Unmarshal(payload, &dataMap); err != nil {
		// JSON 解析失败，包装成 {"_raw": 原始值}
		f.logger.WithFields(logrus.Fields{
			"device_id": device.ID,
			"error":     err,
		}).Warn("【遥测上行】payload is not valid JSON object, wrapping as {\"_raw\": ...}")

		// 尝试将 payload 作为 JSON 值解析（可能是字符串、数字、布尔等）
		var rawValue interface{}
		if jsonErr := json.Unmarshal(payload, &rawValue); jsonErr != nil {
			// 如果连 JSON 值都不是，直接作为字符串包装
			rawValue = string(payload)
		}

		// 构造包装后的数据
		dataMap = map[string]interface{}{
			"_raw": rawValue,
		}
	}

	// 转换为 TelemetryDataPoint
	var points []storage.TelemetryDataPoint
	var triggerParam []string
	triggerValues := make(map[string]interface{})

	for key, value := range dataMap {
		points = append(points, storage.TelemetryDataPoint{
			Key:   key,
			Value: value,
		})

		triggerParam = append(triggerParam, key)
		triggerValues[key] = value
	}

	return points, triggerParam, triggerValues, nil
}

// refreshHeartbeat 刷新设备心跳
func (f *TelemetryUplink) refreshHeartbeat(device *model.Device) {
	// 如果没有 HeartbeatService,跳过
	if f.heartbeatService == nil {
		return
	}

	// 获取心跳配置
	config, err := f.heartbeatService.GetConfig(device)
	if err != nil {
		f.logger.WithError(err).WithField("device_id", device.ID).Debug("Failed to get heartbeat config")
		return
	}

	// 无心跳配置,不处理
	if config == nil {
		return
	}

	// 检查是否需要自动上线
	if device.IsOnline != 1 {
		// 设备当前离线,收到消息后自动上线
		statusChanged, err := dal.UpdateDeviceStatus(device.ID, 1)
		if err != nil {
			f.logger.WithError(err).WithField("device_id", device.ID).Error("Failed to auto online device")
			return
		}

		// 只有当状态真的从离线变为在线时，才执行上线通知流程
		if statusChanged {
			f.logger.WithField("device_id", device.ID).Info("Device auto online by business message")

			// 清理缓存
			initialize.DelDeviceCache(device.ID)

			// 获取最新设备信息
			updatedDevice, err := initialize.GetDeviceCacheById(device.ID)
			if err != nil {
				f.logger.WithError(err).Error("Failed to get updated device")
				return
			}

			// SSE通知、自动化、预期数据(异步)
			go f.notifyDeviceOnline(updatedDevice)
		}
	}

	// 刷新心跳 key (优先级: heartbeat > online_timeout)
	if err := f.heartbeatService.RefreshHeartbeat(device, config); err != nil {
		f.logger.WithError(err).WithField("device_id", device.ID).Error("Failed to refresh heartbeat")
	}
}

// checkAndPublishToWS 检查订阅并推送数据到 WebSocket
func (f *TelemetryUplink) checkAndPublishToWS(deviceID, tenantID string, data map[string]interface{}) {
	// 检查是否有订阅者
	ctx := context.Background()
	exists, err := global.REDIS.Exists(ctx, "ws:sub:"+deviceID).Result()
	if err != nil {
		f.logger.WithError(err).WithField("device_id", deviceID).Debug("Failed to check WebSocket subscription")
		return
	}

	if exists == 0 {
		// 无订阅者,跳过推送
		return
	}

	// 构造 WebSocket 事件
	event := global.WSEvent{
		DeviceID:  deviceID,
		TenantID:  tenantID,
		Timestamp: time.Now().UnixMilli(),
		Data:      data,
	}

	// 序列化为 JSON
	jsonData, err := json.Marshal(event)
	if err != nil {
		f.logger.WithError(err).WithField("device_id", deviceID).Error("Failed to marshal WebSocket event")
		return
	}

	// 发布到 Redis Pub/Sub
	if err := global.REDIS.Publish(ctx, "ws:device:"+deviceID, jsonData).Err(); err != nil {
		f.logger.WithError(err).WithField("device_id", deviceID).Debug("WS event publish failed")
		return
	}

	f.logger.WithFields(logrus.Fields{
		"device_id": deviceID,
		"data_keys": len(data),
	}).Debug("WebSocket event published to Redis")
}

// notifyDeviceOnline 通知设备上线(SSE + 自动化 + 预期数据)
func (f *TelemetryUplink) notifyDeviceOnline(device *model.Device) {
	// SSE通知
	var deviceName string
	if device.Name != nil {
		deviceName = *device.Name
	} else {
		deviceName = device.DeviceNumber
	}

	messageData := map[string]interface{}{
		"device_id":   device.DeviceNumber,
		"device_name": deviceName,
		"is_online":   true,
	}

	jsonBytes, _ := json.Marshal(messageData)
	sseEvent := global.SSEEvent{
		Type:     "device_online",
		TenantID: device.TenantID,
		Message:  string(jsonBytes),
	}
	global.TPSSEManager.BroadcastEventToTenant(device.TenantID, sseEvent)

	// 触发自动化
	err := DispatchAutomation(device, service.AutomateFromExt{
		TriggerParamType: model.TRIGGER_PARAM_TYPE_STATUS,
		TriggerParam:     []string{},
		TriggerValues: map[string]interface{}{
			"login": "ON-LINE",
		},
	})
	if err != nil {
		f.logger.WithError(err).WithField("device_id", device.ID).Warn("Automation execution failed")
	}

	// 发送预期数据(延迟3秒)
	time.Sleep(3 * time.Second)
	err = service.GroupApp.ExpectedData.Send(context.Background(), device.ID)
	if err != nil {
		f.logger.WithError(err).WithField("device_id", device.ID).Debug("Failed to send expected data")
	}
}
