package router

import (
	"os"
	"project/internal/nodered"
	"time"

	"project/internal/automationcompat"
	"project/internal/automationguard"
	middleware "project/internal/middleware"
	"project/internal/middleware/response"
	"project/internal/uplink"
	"project/pkg/global"
	"project/pkg/metrics"
	"project/pkg/utils"
	"project/router/apps"

	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/sirupsen/logrus"
	"project/pkg/endpoint"

	// OpenAPI specification
	_ "project/docs"

	swaggerFiles "github.com/swaggo/files"
	"github.com/swaggo/swag"
	"net/http"

	api "project/internal/api"
	pluginidentity "project/internal/api"
	service "project/internal/service"
)

// swagger embed files

func RouterInit() *endpoint.Catalog {

	router := endpoint.NewCatalog()
	router.Use(middleware.AccessLogger(), endpoint.Recover())
	router.Use(middleware.RetireAuthWriters())
	// Swagger文档路由
	router.GET("/swagger/*any", swagger)

	// 创建 metrics 收集器
	m := metrics.NewMetrics("ThingsPanel")
	// 创建内存存储实现
	memStorage := metrics.NewMemoryStorage()
	// 设置存储实现
	m.SetHistoryStorage(memStorage)
	// 开始定期收集系统指标(每15秒)
	m.StartMetricsCollection(15 * time.Second)
	// 注册 metrics 中间件
	router.Use(middleware.MetricsMiddleware(m))
	// 注册 prometheus metrics 接口
	router.GET("/metrics", endpoint.HTTP(promhttp.Handler()))

	// 设置metrics管理器到系统监控服务
	service.SetMetricsManager(m)

	// 添加静态文件路由
	router.StaticFile("/metrics-viewer", "./static/metrics-viewer.html")

	// 处理文件访问请求
	router.GET("/files/*filepath", func(c *endpoint.Call) {
		filepath := c.Param("filepath")
		c.File("./files" + filepath)
	})

	// router.GET("/swagger/*any", swagger)

	router.Use(middleware.Cors())
	// Credential routes precede full-body operation logging and ordinary JWT auth.
	api.RegisterBrokerAIToolRoutes(router)
	api.RegisterMCPRoutes(router)
	api.RegisterMarketInstallProviderRoutes(router)
	api.RegisterDictionaryAuthorizationRoutes(router)
	router.Use(api.BrokerCommandPlanBodyLimits())
	// 初始化响应处理器
	handler, err := response.NewHandler("configs/messages.yaml", "configs/messages_str.yaml")
	if err != nil {
		logrus.Fatalf("初始化响应处理器失败: %v", err)
	}

	controllers := new(api.Controller)
	// This read-only identity assertion carries the original user token. Keep
	// it outside operation-log middleware and require JWT session validation.
	router.GET("/api/v1/auth/sso/identity", middleware.JWTAuth(), api.PlatformSSOIdentity)
	router.GET("/api/v1/auth/session-status", middleware.CommunitySessionStatus)
	router.GET("/api/v1/notification/session-context", middleware.JWTAuth(), controllers.NotificationIdentityApi.SessionContext)
	// Dedicated deployment credentials protect these reads. Mount them before
	// operation logging so credentials and member contact details are excluded.
	reader := api.NewNotificationMemberReaderFromEnv()
	// Explicit legacy capabilities: optional sign-in is disabled until the
	// deployment switches its single authentication owner and ingress together.
	for _, path := range []string{"/api/v1/auth/login-options", "/api/v1/auth/external/providers"} {
		router.GET(path, func(c *endpoint.Call) {
			c.Header("Cache-Control", "no-store")
			if os.Getenv("TP_AUTH_OWNER") == "encore" {
				c.JSON(503, map[string]any{"code": 503, "message": "authentication routing is not configured"})
				return
			}
			var data any = map[string]any{"password": map[string]any{"enabled": true}, "external": map[string]any{"enabled": false, "providers": []any{}}, "bindings": map[string]any{"enabled": false}}
			if c.Request.URL.Path == "/api/v1/auth/external/providers" {
				data = []any{}
			}
			c.JSON(200, map[string]any{"code": 200, "message": "success", "data": data})
		})
	}
	router.GET("/api/v1/auth/admin/providers", middleware.JWTAuth(), func(c *endpoint.Call) {
		v, ok := c.Get("claims")
		claims, valid := v.(*utils.UserClaims)
		if !ok || !valid || claims.Authority != "SYS_ADMIN" || claims.Delegated {
			c.JSON(403, map[string]any{"code": 403, "message": "Forbidden"})
			return
		}
		c.Header("Cache-Control", "no-store")
		if os.Getenv("TP_AUTH_OWNER") == "encore" {
			c.JSON(503, map[string]any{"code": 503, "message": "authentication routing is not configured"})
			return
		}
		c.JSON(200, map[string]any{"code": 200, "message": "success", "data": map[string]any{"editable": false, "reason": "native_auth_not_enabled", "providers": []any{}, "callbackUrl": ""}})
	})
	router.GET("/api/v1/notification/source-members/:id", reader.GetMemberContact)
	router.GET("/api/v1/notification/source-app-members/:id", reader.GetAppMemberDevices)
	router.GET("/api/v1/notification/source-app-devices/:id", reader.GetAppDevice)
	router.GET("/api/v1/notification/source-tenants/:id", reader.GetTenantPresence)

	api.RegisterAutomationOwnerRoutes(router, global.DB)

	// 记录操作日志
	router.Use(middleware.OperationLogs())
	// 全局使用
	global.ResponseHandler = handler
	// 命令受理守卫必须在响应中间件之外。
	//
	// 它要记录"这次下发返回了什么"，重试时原样回放。如果它注册在响应中间件
	// 里面，它会先于响应包写入就判定响应已写出，调用方拿到的是空 200——自动化
	// 服务把空包读成拒绝，于是每条命令都显示失败，而设备其实已经动作了。
	// 放在这里，它看到的是完整的响应包，成功与失败两条路都记对。
	// 没有 X-Idempotency-Key 的请求原样放行，控制台与脚本行为不变。
	router.Use(automationguard.Guard(global.DB))
	// 使用中间件
	router.Use(handler.Middleware())

	// 健康检查
	router.GET("/api/v1/system/health/status", middleware.JWTAuth(), api.SystemHealthStatus)
	router.GET("/health", controllers.SystemApi.HealthCheck)

	api := router.Group("api")
	{
		// 无需权限校验
		v1 := api.Group("v1")
		{
			// v1.GET("notice/test", controllers.NoticeTest)
			v1.POST("plugin/heartbeat", middleware.ManagedPluginRuntimeOrLegacy(), controllers.Heartbeat)
			v1.POST("plugin/device/config", middleware.ManagedPluginRuntimeOrLegacy(), controllers.HandleDeviceConfigForProtocolPlugin)
			v1.POST("plugin/modbus/direct-devices", middleware.RequireManagedPluginRuntime(), controllers.ManagedModbusDirectDevices)
			v1.POST("plugin/devices", middleware.ManagedPluginRuntimeOrLegacy(), controllers.HandleDeviceConfigForProtocolPluginByProtocolType)
			v1.POST("plugin/service/access/list", middleware.ManagedPluginRuntimeOrLegacy(), controllers.HandlePluginServiceAccessList)
			v1.POST("plugin/service/access", middleware.ManagedPluginRuntimeOrLegacy(), controllers.HandlePluginServiceAccess)
			v1.POST("login", controllers.Login)
			v1.GET("verification/code", controllers.HandleVerificationCode)
			v1.POST("reset/password", controllers.ResetPassword)
			v1.GET("logo", controllers.HandleLogoList)
			// 设备遥测（ws）
			v1.GET("telemetry/datas/current/ws", controllers.TelemetryDataApi.ServeCurrentDataByWS)
			// 设备在线离线状态（ws） - 兼容旧实现
			v1.GET("device/online/status/ws", controllers.TelemetryDataApi.ServeDeviceStatusByWS)
			// 设备在线离线状态（ws） - 新批量订阅实现（首次消息鉴权，支持 device_ids）
			v1.GET("device/online/status/ws/batch", controllers.TelemetryDataApi.ServeDeviceOnlineStatusWS)
			// 设备遥测keys（ws）
			v1.GET("telemetry/datas/current/keys/ws", controllers.TelemetryDataApi.ServeCurrentDataByKey)
			// 获取系统时间
			v1.GET("systime", controllers.SystemApi.HandleSystime)
			// 查询系统功能设置
			v1.GET("sys_function", controllers.SysFunctionApi.HandleSysFcuntion)
			// 租户邮箱注册
			v1.POST("/tenant/email/register", controllers.UserApi.EmailRegister)
			// 检查是否存在超管
			v1.GET("/tenant/has-admin", controllers.UserApi.HasAdmin)
			// 首次安装状态
			v1.GET("/tenant/setup-state", controllers.UserApi.SetupState)
			// 首次安装超管初始化（语义化新接口）
			v1.POST("/tenant/super-admin/init", controllers.UserApi.InitSuperAdmin)
			// 兼容旧版超管初始化接口
			v1.POST("/tenant/market-register", controllers.UserApi.MarketRegister)
			// 网关自动注册
			v1.POST("/device/gateway-register", controllers.DeviceApi.GatewayRegister)
			// 网关子设备注册
			v1.POST("/device/gateway-sub-register", controllers.DeviceApi.GatewaySubRegister)
			// 获取系统版本
			v1.GET("sys_version", controllers.SystemApi.HandleSysVersion)
		}

		// 需要权限校验
		v1.Use(middleware.JWTAuth())

		// 需要权限校验
		v1.Use(middleware.CasbinRBAC())
		v1.GET("/devices/:device_id/diagnostics", controllers.DeviceApi.GetDeviceDiagnostics)
		v1.GET("/applications/node-red", nodered.Entry)
		v1.PUT("/applications/node-red", nodered.Entry)
		v1.POST("/applications/node-red/install", nodered.Entry)
		v1.POST("/applications/node-red/upgrade", nodered.Entry)
		v1.POST("/applications/node-red/uninstall", nodered.Entry)
		v1.POST("/applications/node-red/session", nodered.Entry)
		v1.GET("/applications/node-red/notification-policies", nodered.Policies)
		v1.POST("/applications/node-red/notifications", nodered.Notify)
		v1.GET("/automation/runtime", func(c *endpoint.Call) {
			c.Header("Cache-Control", "no-store")
			mode, err := uplink.CurrentAutomationMode()
			if err != nil {
				c.JSON(503, map[string]any{"code": 503, "message": "automation configuration invalid"})
				return
			}
			c.JSON(200, map[string]any{"code": 200, "message": "success", "data": map[string]any{"mode": mode}})
		})
		// SSE服务
		SSERouter(v1)

		{
			apps.Model.User.InitUser(v1) // 用户模块

			apps.Model.Role.Init(v1) // 角色管理

			apps.Model.Casbin.Init(v1) // 权限管理

			apps.Model.Dict.InitDict(v1) // 字典模块

			apps.Model.UpLoad.Init(v1) // 文件上传

			apps.Model.ProtocolPlugin.InitProtocolPlugin(v1) // 协议插件模块

			apps.Model.Device.InitDevice(v1) // 设备

			apps.Model.UiElements.Init(v1) // UI元素控制

			apps.Model.Board.InitBoard(v1) // 首页

			apps.Model.DashboardMenu.Init(v1) // 仪表盘菜单绑定

			pluginidentity.RegisterAlgorithms(v1)
			apps.Model.TelemetryData.InitTelemetryData(v1) // 遥测数据

			apps.Model.AttributeData.InitAttributeData(v1) // 属性数据

			apps.Model.CommandData.InitCommandData(v1) // 命令数据

			apps.Model.OperationLog.Init(v1) // 操作日志

			apps.Model.Logo.Init(v1) // logo

			apps.Model.DataPolicy.Init(v1) // 数据清理

			apps.Model.DeviceConfig.Init(v1) // 设备配置

			v1.POST("plugin/runtime/identity", pluginidentity.RequirePluginManagerSession, pluginidentity.IssuePluginRuntimeIdentity)
			v1.POST("plugin/runtime/identity/revoke", pluginidentity.RequirePluginManagerSession, pluginidentity.RevokePluginRuntimeIdentity)
			// Plugin one-click installation (platform administrator; tenants configure their own service access points)
			v1.GET("plugin/catalog", pluginidentity.RequirePluginManagerSession, pluginidentity.PluginInstallCatalog)
			v1.GET("plugin/installs", pluginidentity.RequirePluginManagerSession, pluginidentity.PluginInstallList)
			v1.POST("plugin/installs", pluginidentity.RequirePluginManagerSession, pluginidentity.PluginInstallCreate)
			v1.GET("plugin/installs/:id", pluginidentity.RequirePluginManagerSession, pluginidentity.PluginInstallGet)
			v1.PUT("plugin/installs/:id/config", pluginidentity.RequirePluginManagerSession, pluginidentity.PluginInstallConfig)
			v1.POST("plugin/installs/:id/enable", pluginidentity.RequirePluginManagerSession, pluginidentity.PluginInstallEnable)
			v1.POST("plugin/installs/:id/disable", pluginidentity.RequirePluginManagerSession, pluginidentity.PluginInstallDisable)
			v1.POST("plugin/installs/:id/retry", pluginidentity.RequirePluginManagerSession, pluginidentity.PluginInstallRetry)
			v1.DELETE("plugin/installs/:id", pluginidentity.RequirePluginManagerSession, pluginidentity.PluginInstallUninstall)

			apps.Model.DataScript.Init(v1) // 数据处理脚本

			apps.Model.Alarm.Init(v1) // 告警模块

			apps.Model.Scene.Init(v1) // 场景

			apps.Model.SceneAutomations.Init(v1) // 场景联动

			apps.Model.SysFunction.Init(v1) // 功能设置

			apps.Model.ServicePlugin.Init(v1) // 插件管理

			apps.Model.OpenAPIKey.InitOpenAPIKey(v1)

			apps.Model.MessagePush.Init(v1)

			// 初始化系统监控路由
			apps.Model.SystemMonitor.InitSystemMonitor(v1, m)

			// A30 旧客户端兼容适配，影子挂载。
			//
			// 只在 AUTOMATION_COMPAT_MODE=shadow 时注册，路径是 /api/v1/compat/*，
			// 旧引擎继续服务真正的旧路径，所以这一步不会让任何设备被执行两次。
			// 接管（把适配器挂到 /api/v1/scene 等真实路径上）属于 A33，届时同一个
			// 提交里要删掉 apps.Model.Scene / SceneAutomations / Alarm 的旧注册，
			// 否则重复注册会导致启动失败。
			if compatCfg, err := automationcompat.ConfigFromEnv(); err != nil {
				logrus.Warnf("自动化兼容适配未启用：%v", err)
			} else if compatCfg.Mode == automationcompat.ModeShadow {
				automationcompat.MountShadow(v1, automationcompat.NewHandlers(automationcompat.Deps{
					Core:   automationcompat.NewCoreClient(compatCfg.CoreBaseURL, compatCfg.Timeout),
					Sunset: compatCfg.Sunset,
				}))
				logrus.Infof("自动化兼容适配已挂载到 /api/v1/compat，到期日 %s",
					compatCfg.Sunset.Format("2006-01-02"))
			}
			// 数据转发（北向服务）
			apps.Model.Northbound.InitNorthbound(v1)
		}
	}

	return router
}

// Expose only the bundled UI and the generated specification.
func swagger(c *endpoint.Call) {
	switch c.Param("any") {
	case "/doc.json":
		data, err := swag.ReadDoc()
		if err != nil {
			c.AbortWithStatus(500)
			return
		}
		c.Header("Content-Type", "application/json")
		_, _ = c.Writer.WriteString(data)
	case "/index.html", "/":
		c.Header("Content-Type", "text/html; charset=utf-8")
		_, _ = c.Writer.WriteString(`<!doctype html><html><head><title>ThingsPanel API</title><link rel="stylesheet" href="/swagger/swagger-ui.css"></head><body><div id="swagger-ui"></div><script src="/swagger/swagger-ui-bundle.js"></script><script>SwaggerUIBundle({url:"/swagger/doc.json",dom_id:"#swagger-ui"})</script></body></html>`)
	default:
		h := swaggerFiles.NewHandler()
		h.Prefix = "/swagger"
		if c.Request.Method != http.MethodGet {
			c.AbortWithStatus(405)
			return
		}
		h.ServeHTTP(c.Writer, c.Request)
	}
}
