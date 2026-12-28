package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"project/internal/service"
	"project/pkg/errcode"
	"project/pkg/global"

	"github.com/gorilla/websocket"
	"github.com/sirupsen/logrus"
	"project/pkg/endpoint"
)

const statusWSWriteTimeout = 10 * time.Second
const statusWSJoinTimeout = 2 * time.Second

func waitStatusWSExit(done <-chan struct{}, worker string) {
	select {
	case <-done:
	case <-time.After(statusWSJoinTimeout):
		logrus.WithField("worker", worker).Warn("status WebSocket shutdown timed out")
	}
}

func parseWSDeviceIDs(initMap map[string]interface{}) ([]string, error) {
	items, ok := initMap["device_ids"].([]interface{})
	if !ok || len(items) == 0 {
		return nil, errors.New("device_ids must be a non-empty array")
	}
	ids := make([]string, 0, len(items))
	for _, item := range items {
		id, ok := item.(string)
		if !ok || strings.TrimSpace(id) == "" {
			return nil, errors.New("device_ids must contain non-empty strings")
		}
		ids = append(ids, strings.TrimSpace(id))
	}
	return ids, nil
}

// ServeDeviceOnlineStatusWS 通过 WebSocket 提供设备在线状态订阅
// @Router       /api/v1/device/online/status/ws/batch [get]
func (*TelemetryDataApi) ServeDeviceOnlineStatusWS(c *endpoint.Call) {
	// 升级 WebSocket 连接
	conn, err := Wsupgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		c.Error(errcode.WithData(errcode.CodeSystemError, "WebSocket upgrade failed"))
		return
	}
	defer conn.Close()
	writeInitial := func(kind int, data []byte) error {
		_ = conn.SetWriteDeadline(time.Now().Add(statusWSWriteTimeout))
		return conn.WriteMessage(kind, data)
	}

	clientIP := conn.RemoteAddr().String()
	logrus.Infof("收到新的 WebSocket 连接: %s", clientIP)

	// 读取客户端首条消息（用于鉴权 + 指定 device_ids）
	msgType, msg, err := conn.ReadMessage()
	if err != nil {
		logrus.Error("读取初始消息失败:", err)
		_ = writeInitial(websocket.TextMessage, []byte("Failed to read initial message"))
		return
	}

	var initMap map[string]interface{}
	if err := json.Unmarshal(msg, &initMap); err != nil {
		logrus.Error("初始消息 JSON 格式无效:", err)
		_ = writeInitial(msgType, []byte("Invalid initial message format"))
		return
	}

	deviceIDs, err := parseWSDeviceIDs(initMap)
	if err != nil {
		_ = writeInitial(msgType, []byte(err.Error()))
		return
	}

	// Browser clients use the first frame. Service clients can use standard headers.
	if _, ok := initMap["token"]; !ok && c.GetHeader("Authorization") != "" {
		initMap["token"] = strings.TrimPrefix(c.GetHeader("Authorization"), "Bearer ")
	}
	if _, ok := initMap["x-api-key"]; !ok && c.GetHeader("X-Api-Key") != "" {
		initMap["x-api-key"] = c.GetHeader("X-Api-Key")
	}
	claims, err := validateAuth(initMap)
	if err != nil {
		logrus.WithError(err).Error("鉴权失败")
		_ = writeInitial(msgType, []byte(err.Error()))
		return
	}

	deviceIDs, err = authorizeWSDeviceIDs(claims, deviceIDs)
	if err != nil {
		_ = writeInitial(msgType, []byte(err.Error()))
		return
	}

	logrus.Infof("WebSocket 鉴权通过 - 用户ID: %s, 租户ID: %s, 订阅设备数: %d", claims.ID, claims.TenantID, len(deviceIDs))

	// 组装并发送初始状态（数组形式）
	initialList := make([]map[string]interface{}, 0, len(deviceIDs))
	for _, did := range deviceIDs {
		st, err := service.GroupApp.Device.GetDeviceOnlineStatus(did)
		if err != nil {
			logrus.WithError(err).WithField("device_id", did).Warn("查询当前设备状态失败，跳过")
			continue
		}
		initialList = append(initialList, map[string]interface{}{
			"device_id": did,
			"is_online": st["is_online"],
			"timestamp": time.Now().UnixMilli(),
		})
	}
	if b, err := json.Marshal(initialList); err == nil {
		if err := writeInitial(msgType, b); err != nil {
			logrus.WithError(err).Error("发送初始状态失败")
			return
		}
	}

	// 订阅对应 Redis 通道并转发（支持多通道）
	ctx, cancel := context.WithCancel(context.Background())
	var stopOnce sync.Once
	stop := func() { stopOnce.Do(func() { cancel(); _ = conn.Close() }) }

	channels := make([]string, 0, len(deviceIDs))
	for _, did := range deviceIDs {
		channels = append(channels, fmt.Sprintf("device:%s:status", did))
	}

	pubsub := global.REDIS.Subscribe(ctx, channels...)
	forwardDone := make(chan struct{})
	defer func() {
		stop()
		closed := make(chan struct{})
		go func() { _ = pubsub.Close(); close(closed) }()
		waitStatusWSExit(closed, "batch pubsub close")
		waitStatusWSExit(forwardDone, "batch forward")
	}()

	var mu sync.Mutex

	// 转发 goroutine
	go func() {
		defer close(forwardDone)
		ch := pubsub.Channel()
		for {
			select {
			case <-ctx.Done():
				return
			case msg, ok := <-ch:
				if !ok {
					logrus.Warn("Redis 通道关闭")
					stop()
					return
				}

				// 尝试将 payload 解析为 JSON 并注入 device_id（从 channel 中解析）
				var out []byte
				payload := []byte(msg.Payload)
				deviceID := ""
				// Redis channel 预期格式: device:{device_id}:status
				parts := strings.Split(msg.Channel, ":")
				if len(parts) >= 3 {
					deviceID = parts[1]
				}

				var payloadMap map[string]interface{}
				if err := json.Unmarshal(payload, &payloadMap); err == nil {
					// 合并 device_id（覆盖或添加）
					payloadMap["device_id"] = deviceID
					if b, err := json.Marshal(payloadMap); err == nil {
						out = b
					} else {
						// 若 Marshal 失败则兜底为原始 payload 包装
						out, _ = json.Marshal(map[string]interface{}{"device_id": deviceID, "payload": string(payload)})
					}
				} else {
					// 非 JSON payload，包装为结构化对象
					out, _ = json.Marshal(map[string]interface{}{"device_id": deviceID, "payload": string(payload)})
				}

				mu.Lock()
				_ = conn.SetWriteDeadline(time.Now().Add(statusWSWriteTimeout))
				err := conn.WriteMessage(websocket.TextMessage, out)
				mu.Unlock()
				if err != nil {
					logrus.WithError(err).Error("写入 WebSocket 失败，结束连接")
					stop()
					return
				}
			}
		}
	}()

	// 心跳 + 等待关闭
	for {
		_, wsMsg, err := conn.ReadMessage()
		if err != nil {
			logrus.WithError(err).Info("WebSocket 连接关闭")
			_ = conn.WriteControl(websocket.CloseMessage,
				websocket.FormatCloseMessage(websocket.CloseNormalClosure, "connection closed"),
				time.Now().Add(time.Second))
			stop()
			return
		}
		if string(wsMsg) == "ping" {
			mu.Lock()
			_ = conn.SetWriteDeadline(time.Now().Add(statusWSWriteTimeout))
			err := conn.WriteMessage(msgType, []byte("pong"))
			mu.Unlock()
			if err != nil {
				stop()
				return
			}
		}
	}
}
