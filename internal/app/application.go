package app

import (
	"context"
	"project/initialize"
	"project/internal/automationbridge"
	"project/internal/diagnostics"
	"project/internal/query"
	"project/internal/storage"
	"project/internal/uplink"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/sirupsen/logrus"
	"github.com/spf13/viper"
	"gorm.io/gorm"
)

// Application 结构体用于管理所有应用依赖
type Application struct {
	Config               *viper.Viper
	Logger               *logrus.Logger
	DB                   *gorm.DB
	RedisClient          *redis.Client
	ServiceManager       *ServiceManager
	diagnosticsCollector *diagnostics.Collector

	// Storage 相关
	storageService   storage.Storage
	storageInputChan chan *storage.Message

	// Flow 相关
	uplinkService *UplinkServiceWrapper

	// MQTT 相关
	mqttService *MQTTService

	// Downlink 相关
	downlinkService *DownlinkServiceWrapper
}

// NewCommunityApplication keeps service ownership and start order identical for
// both entry points. Encore supplies its own HTTP listener and passes nil.
func NewCommunityApplication(config, httpService Option) (*Application, error) {
	options := []Option{
		config, WithRsaDecrypt("./configs/rsa_key/private_key.pem"), WithLogger(),
		WithDatabase(), WithRedis(), WithNorthboundSource(), WithStorageService(),
		WithFlowService(), WithHeartbeatMonitor(), WithDiagnostics(),
		WithMQTTService(), WithDownlinkService(), WithGRPCService(),
	}
	if httpService != nil {
		options = append(options, httpService)
	}
	return NewApplication(append(options, WithCronService(), WithTelemetry())...)
}

// NewApplication 创建并初始化应用
func NewApplication(options ...Option) (*Application, error) {
	if err := automationbridge.Initialize(); err != nil {
		return nil, err
	}
	app := &Application{
		Logger:         logrus.New(),
		ServiceManager: NewServiceManager(),
	}

	// 应用所有选项
	for _, option := range options {
		if err := option(app); err != nil {
			return nil, err
		}
	}

	// 设置查询默认DB
	if app.DB != nil {
		query.SetDefault(app.DB)
	}

	if err := registerNativeAutomationScheduler(app); err != nil {
		return nil, err
	}
	return app, nil
}

// RegisterService 注册一个服务到应用程序
func (app *Application) RegisterService(service Service) {
	app.ServiceManager.RegisterService(service)
}

// Start 启动所有注册的服务
func (app *Application) Start() error {
	return app.ServiceManager.StartAll()
}

// StartContext permits cancellation while MQTT or other contextual services start.
func (app *Application) StartContext(ctx context.Context) error {
	return app.ServiceManager.StartAllContext(ctx)
}

// Shutdown 优雅关闭所有资源
func (app *Application) Shutdown() {
	logrus.Info("开始关闭应用...")

	// 停止所有服务（包括 Storage）
	app.ServiceManager.StopAll()
	if app.diagnosticsCollector != nil {
		app.diagnosticsCollector.Stop(2 * time.Second)
	}

	// 关闭数据库连接
	if app.RedisClient != nil {
		app.RedisClient.Close()
		app.Logger.Info("Redis connection closed")
	}

	if err := initialize.CloseRelationalResources(); err != nil {
		app.Logger.WithError(err).Error("relational database pools close failed")
	}

	app.Logger.Info("所有资源已成功清理")
	logrus.Info("应用关闭完成")
}

// Wait 等待所有服务完成
func (app *Application) Wait() {
	app.ServiceManager.Wait()
}

// Option 定义应用程序初始化选项
type Option func(*Application) error

// GetUpFlowBus 获取上行消息总线（供 Adapter 层调用）
func (a *Application) GetUplinkBus() *uplink.Bus {
	if a.uplinkService == nil {
		return nil
	}
	return a.uplinkService.GetBus()
}
