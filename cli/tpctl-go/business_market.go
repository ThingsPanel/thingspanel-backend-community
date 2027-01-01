package main

// User-facing routes only. A Node-RED session issues a bearer ticket and its
// notification endpoints require a runtime identity, not a user session.
func marketOps() []businessOp {
	const plugin = "/api/v1/plugin/installs"
	const algorithm = "/api/v1/algorithms"
	const market = "/api/v1/device/template/market"
	const nodeRed = "/api/v1/applications/node-red"
	const mcp = "/api/v1/mcp"
	return []businessOp{
		{Name: "plugin.catalog", Method: "GET", Path: "/api/v1/plugin/catalog", Summary: "平台管理员查看可安装插件、配置字段和当前安装状态"},
		{Name: "plugin.list", Method: "GET", Path: plugin, Summary: "列出插件安装实例和健康状态"},
		{Name: "plugin.get", Method: "GET", Path: plugin + "/:id", Summary: "按安装实例 ID 查询插件状态、步骤和事件"},
		{Name: "plugin.install", Method: "POST", Path: plugin, Summary: "从目录安装插件，按目录 fields 提供字符串配置，提交后用 plugin get 核对状态", Write: true, Required: []string{"plugin_id"}, Example: `{"plugin_id":"{pluginID}","config":{}}`},
		{Name: "plugin.configure", Method: "PUT", Path: plugin + "/:id/config", Summary: "修改插件配置，未提供的密钥保持不变", Write: true, Destructive: true, Required: []string{"config"}, Example: `{"config":{"{fieldName}":"{value}"}}`},
		{Name: "plugin.enable", Method: "POST", Path: plugin + "/:id/enable", Summary: "启用已安装插件", Write: true},
		{Name: "plugin.disable", Method: "POST", Path: plugin + "/:id/disable", Summary: "停用插件，可能中断采集", Write: true, Destructive: true},
		{Name: "plugin.retry", Method: "POST", Path: plugin + "/:id/retry", Summary: "查看失败事件并排除原因后重试插件操作", Write: true, Destructive: true},
		{Name: "plugin.uninstall", Method: "DELETE", Path: plugin + "/:id", Summary: "卸载插件实例，先检查依赖设备", Write: true, Destructive: true},

		{Name: "algorithm.catalog", Method: "GET", Path: algorithm, Summary: "查看算法目录与租户安装情况，企业算法仅展示"},
		{Name: "algorithm.install", Method: "POST", Path: algorithm + "/install", Summary: "为当前租户安装可用算法", Write: true, Required: []string{"algorithm_id"}, Example: `{"algorithm_id":"moving-average"}`},
		{Name: "algorithm.uninstall", Method: "POST", Path: algorithm + "/uninstall", Summary: "卸载算法，需先移除设备与模板绑定", Write: true, Destructive: true, Required: []string{"algorithm_id"}, Example: `{"algorithm_id":"moving-average"}`},
		{Name: "algorithm.bindings", Method: "GET", Path: algorithm + "/bindings", Summary: "查询算法绑定，须提供 scope（device 或 template）和 scope_id", Query: []string{"scope", "scope_id"}},
		{Name: "algorithm.bind", Method: "POST", Path: algorithm + "/bindings", Summary: "保存设备或模板算法绑定，输出点以 algo_ 开头，窗口取 3 到 100", Write: true, Required: []string{"scope", "scope_id", "algorithm_id", "input_key", "output_key", "window", "enabled"}, Example: `{"scope":"device","scope_id":"{deviceID}","algorithm_id":"moving-average","input_key":"temperature","output_key":"algo_temperature_mean","window":5,"enabled":true}`},
		{Name: "algorithm.unbind", Method: "POST", Path: algorithm + "/remove", Summary: "移除指定设备或模板的算法绑定", Write: true, Destructive: true, Required: []string{"scope", "scope_id", "algorithm_id"}, Example: `{"scope":"device","scope_id":"{deviceID}","algorithm_id":"moving-average"}`},
		{Name: "algorithm.logs", Method: "GET", Path: algorithm + "/logs", Summary: "按必填 device_id 查询最近 50 条算法运行记录", Query: []string{"device_id"}},

		{Name: "market.templates", Method: "GET", Path: market + "/list", Summary: "搜索设备模板市场，sort_by 可选 latest 或 hottest", Query: []string{"keyword", "category", "sort_by", "page", "page_size"}},
		{Name: "market.template", Method: "GET", Path: market + "/detail/:market_id", Summary: "查看市场设备模板详情和版本"},
		{Name: "market.install-template", Method: "POST", Path: market + "/install", Summary: "安装指定版本的设备模板，通过受保护的输入提供市场令牌", Write: true, Required: []string{"market_template_id", "version", "market_token"}, Example: `{"market_template_id":"{marketTemplateID}","version":"{exactVersion}","market_token":"{marketToken}"}`},
		{Name: "market.publish-template", Method: "POST", Path: market + "/publish", Summary: "向外部市场发布设备配置，先核对公开内容和发布授权", Write: true, Destructive: true, Required: []string{"device_config_id", "market_token"}, Example: `{"device_config_id":"{deviceConfigID}","market_name":"机房环境仪","version":"1.0.0","market_token":"{marketToken}"}`},

		{Name: "node-red.status", Method: "GET", Path: nodeRed, Summary: "查询 Node-RED 安装状态、版本和管理权限"},
		{Name: "node-red.install", Method: "POST", Path: nodeRed + "/install", Summary: "为指定部署租户安装托管 Node-RED", Write: true},
		{Name: "node-red.configure", Method: "PUT", Path: nodeRed, Summary: "设置 Node-RED 启用状态，停用可能中断流程", Write: true, Destructive: true, Required: []string{"enabled"}, Example: `{"enabled":true}`},
		{Name: "node-red.upgrade", Method: "POST", Path: nodeRed + "/upgrade", Summary: "升级托管 Node-RED", Write: true, Destructive: true},
		{Name: "node-red.uninstall", Method: "POST", Path: nodeRed + "/uninstall", Summary: "卸载托管 Node-RED 并保留数据，keepData 必须为 true", Write: true, Destructive: true, Required: []string{"keepData"}, Example: `{"keepData":true}`},

		{Name: "mcp.status", Method: "GET", Path: mcp + "/status", Summary: "平台超级管理员查询托管 MCP 的版本、可用性和安装状态"},
		{Name: "mcp.install", Method: "POST", Path: mcp + "/install", Summary: "注册已部署且版本匹配的托管 MCP 服务", Write: true},
		{Name: "mcp.uninstall", Method: "POST", Path: mcp + "/uninstall", Summary: "移除托管 MCP 注册，停止平台工具调用入口", Write: true, Destructive: true},
	}
}
