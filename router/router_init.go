package router

import (
	"fmt"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/spf13/viper"
	"project/internal/automationguard"
	middleware "project/internal/middleware"
	"project/internal/middleware/response"
	"project/internal/nodered"
	"project/internal/servicecredential"
	"project/pkg/endpoint"
	"project/pkg/global"
	"project/pkg/metrics"
	"project/router/apps"
	"time"
	// OpenAPI specification
	swaggerFiles "github.com/swaggo/files"
	"github.com/swaggo/swag"
	"net/http"
	_ "project/docs"
	api "project/internal/api"
	service "project/internal/service"
)

// Patterns describes the HTTP contract without loading deployment files,
// registering global collectors or launching background tasks.
func Patterns() []endpoint.Operation {
	ops := declare(nil, nil, nil)
	for i := range ops {
		ops[i].Serve = nil
	}
	return ops
}

// NewOperations initializes the HTTP dependencies once for the selected host.
func NewOperations() ([]endpoint.Operation, error) {
	handler, err := response.NewHandler("configs/messages.yaml", "configs/messages_str.yaml")
	if err != nil {
		return nil, fmt.Errorf("load response messages: %w", err)
	}
	global.ResponseHandler = handler
	netatmo, err := servicecredential.NewNetatmoReviewRoutes(global.DB, global.REDIS, []byte(viper.GetString("jwt.key")), netatmoNativePermission)
	if err != nil {
		return nil, fmt.Errorf("Netatmo review configuration unavailable: %w", err)
	}
	m := metrics.NewMetrics("ThingsPanel")
	m.SetHistoryStorage(metrics.NewMemoryStorage())
	m.StartMetricsCollection(15 * time.Second)
	service.SetMetricsManager(m)
	return declare(m, handler, netatmo), nil
}

// Require the actual registered native Casbin resource and current owner;
// never rely on the legacy unregistered-resource passthrough.
func netatmoNativePermission(owner servicecredential.OwnerPrincipal, resource string) bool {
	if resource != "api/v1/service/access" && resource != "api/v1/device/service/access/batch" {
		return false
	}
	return global.CasbinEnforcer != nil && owner.Authority == "TENANT_ADMIN" && !owner.Delegated && owner.UserID != "" && owner.TenantID != "" && service.GroupApp.Casbin.GetUrl(resource) && service.GroupApp.Casbin.Verify(owner.UserID, resource)
}
func declare(m *metrics.Metrics, handler *response.Handler, netatmo *servicecredential.NetatmoReviewRoutes) []endpoint.Operation {
	router := endpoint.NewScope()
	servicecredential.RegisterNetatmoReviewRoutes(router, netatmo)
	router.Use(middleware.AccessLogger(), endpoint.Recover())
	router.GET("/swagger/*any", swagger)
	router.Use(middleware.MetricsMiddleware(m))
	// 注册 prometheus metrics 接口
	router.GET("/metrics", endpoint.HTTP(promhttp.Handler()))

	// 添加静态文件路由
	router.StaticFile("/metrics-viewer", "./static/metrics-viewer.html")

	// 处理文件访问请求
	router.GET("/files/*filepath", func(c *endpoint.Call) {
		filepath := c.Param("filepath")
		c.File("./files" + filepath)
	})

	router.Use(middleware.Cors())
	// Credential routes precede full-body operation logging and ordinary JWT auth.
	api.RegisterBrokerAIToolRoutes(router)
	api.RegisterMCPRoutes(router)
	api.RegisterMarketInstallProviderRoutes(router)
	api.RegisterDictionaryAuthorizationRoutes(router)
	router.Use(api.BrokerCommandPlanBodyLimits())
	controllers := api.Controllers
	// This read-only identity assertion carries the original user token. Keep
	// it outside operation-log middleware and require JWT session validation.
	router.GET("/api/v1/auth/sso/identity", middleware.JWTAuth(), api.PlatformSSOIdentity)
	// Dedicated deployment credentials protect these reads. Mount them before
	// operation logging so credentials and member contact details are excluded.
	reader := api.NewNotificationMemberReaderFromEnv()
	router.GET("/api/v1/notification/source-members/:id", reader.GetMemberContact)
	router.GET("/api/v1/notification/source-app-members/:id", reader.GetAppMemberDevices)
	router.GET("/api/v1/notification/source-app-devices/:id", reader.GetAppDevice)
	router.GET("/api/v1/notification/source-tenants/:id", reader.GetTenantPresence)

	api.RegisterAutomationOwnerRoutes(router, global.DB)

	// 记录操作日志
	router.Use(middleware.OperationLogs())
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

	apiRoot := router.Group("api")
	{
		// 插件使用独立的实例身份，其余公开入口按各自契约鉴权。
		v1 := apiRoot.Group("v1")
		{
			pluginIdentity := middleware.RequireManagedPluginRuntime()
			v1.POST("plugin/heartbeat", pluginIdentity, controllers.Heartbeat)
			v1.POST("plugin/device/config", pluginIdentity, controllers.HandleDeviceConfigForProtocolPlugin)
			v1.POST("plugin/modbus/direct-devices", pluginIdentity, controllers.ManagedModbusDirectDevices)
			v1.POST("plugin/devices", pluginIdentity, controllers.HandleDeviceConfigForProtocolPluginByProtocolType)
			v1.POST("plugin/service/access/list", pluginIdentity, controllers.HandlePluginServiceAccessList)
			v1.POST("plugin/service/access", pluginIdentity, controllers.HandlePluginServiceAccess)
			v1.POST("plugin/commands/claim", pluginIdentity, api.PluginClaimCommand)
			v1.POST("plugin/commands/complete", pluginIdentity, api.PluginCompleteCommand)
			v1.GET("logo", controllers.HandleLogoList)
			// 设备遥测（ws）
			v1.GET("telemetry/datas/current/ws", controllers.TelemetryDataApi.ServeCurrentDataByWS)
			v1.GET("device/online/status/ws/batch", controllers.TelemetryDataApi.ServeDeviceOnlineStatusWS)
			// 设备遥测keys（ws）
			v1.GET("telemetry/datas/current/keys/ws", controllers.TelemetryDataApi.ServeCurrentDataByKey)
			// 获取系统时间
			v1.GET("systime", controllers.SystemApi.HandleSystime)
			// 查询系统功能设置
			v1.GET("sys_function", controllers.SysFunctionApi.HandleSysFcuntion)
			// 网关自动注册
			v1.POST("/device/gateway-register", controllers.DeviceApi.GatewayRegister)
			// 网关子设备注册
			v1.POST("/device/gateway-sub-register", controllers.DeviceApi.GatewaySubRegister)
			// 获取系统版本
			v1.GET("sys_version", controllers.SystemApi.HandleSysVersion)
			// 设备动态认证（一型一密）
			v1.POST("/device/auth", controllers.DeviceAuthApi.DeviceAuth)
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

			api.RegisterAlgorithms(v1)
			apps.Model.TelemetryData.InitTelemetryData(v1) // 遥测数据

			apps.Model.AttributeData.InitAttributeData(v1) // 属性数据

			apps.Model.CommandData.InitCommandData(v1) // 命令数据

			apps.Model.OperationLog.Init(v1) // 操作日志

			apps.Model.Logo.Init(v1) // logo

			apps.Model.DataPolicy.Init(v1) // 数据清理

			apps.Model.DeviceConfig.Init(v1) // 设备配置

			v1.POST("plugin/runtime/identity", api.IssuePluginRuntimeIdentity)
			v1.POST("plugin/runtime/identity/revoke", api.RevokePluginRuntimeIdentity)
			// Plugin one-click installation (platform administrator; tenants configure their own service access points)
			v1.GET("plugin/catalog", api.PluginInstallCatalog)
			v1.GET("plugin/installs", api.PluginInstallList)
			v1.POST("plugin/installs", api.PluginInstallCreate)
			v1.GET("plugin/installs/:id", api.PluginInstallGet)
			v1.PUT("plugin/installs/:id/config", api.PluginInstallConfig)
			v1.POST("plugin/installs/:id/enable", api.PluginInstallEnable)
			v1.POST("plugin/installs/:id/disable", api.PluginInstallDisable)
			v1.POST("plugin/installs/:id/retry", api.PluginInstallRetry)
			v1.DELETE("plugin/installs/:id", api.PluginInstallUninstall)

			apps.Model.DataScript.Init(v1) // 数据处理脚本

			apps.Model.SysFunction.Init(v1) // 功能设置

			apps.Model.ServicePlugin.Init(v1) // 插件管理

			apps.Model.OpenAPIKey.InitOpenAPIKey(v1)

			apps.Model.MessagePush.Init(v1)

			// 初始化系统监控路由
			apps.Model.SystemMonitor.InitSystemMonitor(v1)

			// 数据转发（北向服务）
			apps.Model.Northbound.InitNorthbound(v1)
		}
	}

	return router.Operations()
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
