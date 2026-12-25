// Package community owns the singleton services behind the Encore community API.
// It never starts an HTTP listener. Only one instance may own the configured MQTT client.
package community

import (
	"context"
	"errors"
	"project/internal/api"
	"project/internal/app"
	"project/internal/automationbridge"
	"project/pkg/endpoint"
	"project/pkg/global"
	"project/router"
	"sync"
)

type Runtime struct {
	*endpoint.Catalog
	application *app.Application
	cancel      context.CancelFunc
	stop        sync.Once
}

func Start(config, version string) (*Runtime, error) {
	if config == "" {
		return nil, errors.New("community configuration missing")
	}
	if err := automationbridge.Initialize(); err != nil {
		return nil, err
	}
	global.SYSTEM_VERSION = version
	application, err := app.NewApplication(app.WithConfigFile(config), app.WithRsaDecrypt("./configs/rsa_key/private_key.pem"),
		app.WithLogger(), app.WithDatabase(), app.WithRedis(), app.WithNorthboundSource(), app.WithStorageService(),
		app.WithFlowService(), app.WithHeartbeatMonitor(), app.WithDiagnostics(), app.WithMQTTService(),
		app.WithDownlinkService(), app.WithGRPCService(), app.WithCronService(), app.WithTelemetry())
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	if err := application.StartContext(ctx); err != nil {
		cancel()
		return nil, err
	}
	rt := &Runtime{Catalog: router.RouterInit(), application: application, cancel: cancel}
	app.StartHealthMonitor(ctx)
	api.StartPluginInstallEngine(ctx)
	return rt, nil
}
func (rt *Runtime) Close() { rt.stop.Do(func() { rt.cancel(); rt.application.Shutdown() }) }
