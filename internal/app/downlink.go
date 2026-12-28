package app

import (
	"context"
	"fmt"
	"github.com/sirupsen/logrus"
)

// DownlinkServiceWrapper 下行服务包装器
type DownlinkServiceWrapper struct {
	ctx      context.Context
	cancel   context.CancelFunc
	logger   *logrus.Logger
	commands *brokerCommandWorker
}

// Name 服务名称
func (s *DownlinkServiceWrapper) Name() string {
	return "Downlink 下行服务"
}

// Start 启动服务
func (s *DownlinkServiceWrapper) Start() error {
	adapter := GetGlobalMQTTAdapter()
	if adapter == nil {
		return fmt.Errorf("global message adapter not initialized")
	}

	commands, err := startBrokerCommandWorker(s.ctx, adapter, s.logger)
	if err != nil {
		return err
	}
	s.commands = commands

	s.logger.Info("Downlink service started successfully")
	return nil
}

// Stop 停止服务
func (s *DownlinkServiceWrapper) Stop() error {
	s.logger.Info("Stopping downlink service...")
	s.cancel()
	s.commands.Stop()
	s.logger.Info("Downlink service stopped")
	return nil
}

// WithDownlinkService 创建下行服务
func WithDownlinkService() Option {
	return func(a *Application) error {
		ctx, cancel := context.WithCancel(context.Background())

		wrapper := &DownlinkServiceWrapper{
			ctx:    ctx,
			cancel: cancel,
			logger: a.Logger,
		}

		a.RegisterService(wrapper)

		a.downlinkService = wrapper

		return nil
	}
}
