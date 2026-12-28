package mqttadapter

import (
	"context"
	"encoding/json"
	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/sirupsen/logrus"
	bc "project/internal/brokercontract"
	"project/internal/brokermapper"
	"project/internal/uplink"
	"sync"
	"sync/atomic"
)

// Adapter MQTT 适配器
// 负责将 MQTT 消息转换为统一的 DeviceMessage 格式
type Adapter struct {
	ctx                context.Context
	inputProfile       string
	ingressTrust       bc.TrustedMetadata
	retainedProfile    bc.RetainedProfile
	ingressAcceptor    IngressAcceptor
	mapperRepo         *brokermapper.Repository
	mappingMu          sync.RWMutex
	mappingVersions    map[string]string
	bus                *uplink.Bus
	mqttClient         mqtt.Client
	targetPublishers   *targetPublisherPool
	logger             *logrus.Logger
	subscriptionFailed atomic.Bool
}

// NewAdapter 创建 MQTT 适配器
func NewAdapter(bus *uplink.Bus, mqttClient mqtt.Client, logger *logrus.Logger) *Adapter {
	if logger == nil {
		logger = logrus.StandardLogger()
	}

	return &Adapter{
		bus:        bus,
		mqttClient: mqttClient,
		logger:     logger,
	}
}

// GetMQTTClient 获取 MQTT 客户端（供其他模块使用）
func (a *Adapter) GetMQTTClient() mqtt.Client {
	return a.mqttClient
}

// parseEventMethod 从 event payload 中解析 method 字段
func (a *Adapter) parseEventMethod(payload []byte) string {
	var eventData struct {
		Method string `json:"method"`
	}
	if err := json.Unmarshal(payload, &eventData); err != nil {
		a.logger.WithError(err).Debug("Failed to parse event method, using empty string")
		return ""
	}
	return eventData.Method
}

// SetSubscriptionFailed marks a connected client that has lost its subscriptions.
func (a *Adapter) SetSubscriptionFailed(failed bool) { a.subscriptionFailed.Store(failed) }

// Connected requires both a live transport and successful subscriptions.
func (a *Adapter) Connected() bool {
	return a != nil && a.mqttClient != nil && a.mqttClient.IsConnectionOpen() && !a.subscriptionFailed.Load()
}
