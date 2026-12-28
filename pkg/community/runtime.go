// Package community owns the singleton services behind the Encore community API.
// It never starts an HTTP listener. Only one instance may own the configured MQTT client.
package community

import (
	"context"
	"errors"
	"net/http"
	"project/internal/api"
	"project/internal/app"
	"project/pkg/global"
	"project/router"
	"sync"
)

type Runtime struct {
	Handlers    []http.HandlerFunc
	application *app.Application
	cancel      context.CancelFunc
	stop        sync.Once
}

func Start(config, version, signature string) (*Runtime, error) {
	if config == "" {
		return nil, errors.New("community configuration missing")
	}
	global.SYSTEM_VERSION = version
	application, err := app.NewCommunityApplication(app.WithConfigFile(config), nil)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	if err := application.StartContext(ctx); err != nil {
		cancel()
		return nil, err
	}
	ops, err := router.NewOperations()
	if err != nil {
		cancel()
		application.Shutdown()
		return nil, err
	}
	handlers, err := Bind(ops, signature)
	if err != nil {
		cancel()
		application.Shutdown()
		return nil, err
	}
	rt := &Runtime{Handlers: handlers, application: application, cancel: cancel}
	app.StartHealthMonitor(ctx)
	api.StartPluginInstallEngine(ctx)
	return rt, nil
}
func (rt *Runtime) Close() { rt.stop.Do(func() { rt.cancel(); rt.application.Shutdown() }) }
