package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"project/internal/api"
	"project/internal/app"
	"project/pkg/global"

	"github.com/sirupsen/logrus"
)

// @title           ThingsPanel API
// @version         1.0
// @description     ThingsPanel API.
// @schemes         http
// @host      localhost:9999
// @BasePath
// @securityDefinitions.apikey  ApiKeyAuth
// @in                          header
// @name                        x-token
func main() {
	// 解析命令行参数
	// go run . -config ./configs/conf-dev.yml
	configPath := flag.String("config", "", "配置文件路径...")
	showVersion := flag.Bool("version", false, "显示版本并退出")
	flag.Parse()
	if *showVersion {
		fmt.Println(global.SYSTEM_VERSION)
		return
	}

	// 根据是否指定配置文件选择配置加载方式
	var configOption app.Option
	if *configPath != "" {
		configOption = app.WithConfigFile(*configPath)
	} else {
		configOption = app.WithProductionConfig()
	}

	application, err := app.NewCommunityApplication(configOption, app.WithHTTPService())
	if err != nil {
		fmt.Fprintf(os.Stderr, "应用初始化失败: %v\n", err)
		os.Exit(1)
	}

	// Register cancellation before startup, including an unavailable MQTT broker.
	runCtx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()
	// 启动所有服务
	if err := application.StartContext(runCtx); err != nil {
		if runCtx.Err() != nil {
			return
		}
		logrus.Fatalf("启动服务失败: %v", err)
	}

	api.StartPluginInstallEngine(runCtx) // no-op unless TP_AGENT_SOCKET / TP_AGENT_TOKEN_FILE are set

	// WaitGroup entries are released by StopAll, so waiting before Shutdown
	// deadlocks a healthy long-running process. Wait for an OS termination
	// signal, then use the service manager's bounded reverse-order shutdown.
	waitForApplicationShutdown(application, runCtx.Done())
}

func waitForApplicationShutdown(application *app.Application, done <-chan struct{}) {
	<-done
	application.Shutdown()
}
