package main

// The community homepage, a ThingsVis dashboard and a reusable template
// have different lifecycles. Never substitute one resource ID for another.
func dashboardOps() []businessOp {
	const board = "/api/v1/board"
	const menu = "/api/v1/dashboard-menu/:dashboardId"
	const templates = "/api/v1/device/dashboard-templates"
	const market = "/api/v1/device/market"
	const bundles = market + "/bundles"
	const install = bundles + "/install/:id"
	const publication = market + "/dashboard-bundles"
	const binding = `{"bindingKey":"{bindingKey}","localDeviceId":"{deviceID}"}`
	const bundleFields = `"bundleKey":"{bundleKey}","version":"{version}","marketToken":"{marketToken}"`
	return []businessOp{
		{Name: "board.list", Method: "GET", Path: board, Summary: "分页查询租户首页看板", Query: []string{"page", "page_size", "name", "home_flag"}},
		{Name: "board.home", Method: "GET", Path: board + "/home", Summary: "读取租户首页看板"},
		{Name: "board.get", Method: "GET", Path: board + "/:id", Summary: "读取首页看板配置"},
		{Name: "board.create", Method: "POST", Path: board, Write: true, Summary: "创建首页看板，config 为 JSON 字符串，设为首页将替换原首页", Required: []string{"name", "home_flag"}, Example: `{"name":"机房环境监测","home_flag":"N","menu_flag":"N"}`},
		{Name: "board.update", Method: "PUT", Path: board, Write: true, Destructive: true, Summary: "更新首页看板，先用 board get 保留原配置", Required: []string{"id"}, Example: `{"id":"{boardID}","name":"机房温湿度","home_flag":"N","menu_flag":"N"}`},
		{Name: "board.delete", Method: "DELETE", Path: board + "/:id", Write: true, Destructive: true, Summary: "删除首页看板"},
		{Name: "board.trend", Method: "GET", Path: board + "/trend", Summary: "查询设备数量及在线趋势，起止时间为 Unix 时间戳", Query: []string{"tenant_id", "start_time", "end_time"}},
		{Name: "board.devices", Method: "GET", Path: board + "/device", Summary: "读取看板设备信息"},
		{Name: "board.total", Method: "GET", Path: board + "/device/total", Summary: "读取看板设备总数"},
		{Name: "board.tenant", Method: "GET", Path: board + "/tenant", Summary: "读取看板租户信息"},
		{Name: "board.tenant-users", Method: "GET", Path: board + "/tenant/user/info", Summary: "读取看板租户用户统计"},
		{Name: "board.tenant-devices", Method: "GET", Path: board + "/tenant/device/info", Summary: "读取看板租户设备统计"},

		{Name: "dashboard.menu", Method: "GET", Path: menu, Summary: "查询 ThingsVis 大屏菜单绑定"},
		{Name: "dashboard.set-menu", Method: "PUT", Path: menu, Write: true, Summary: "设置大屏菜单名称、顺序和显示状态", Required: []string{"menu_name"}, Example: `{"menu_name":"机房环境监测","sort":1,"enabled":true}`},
		{Name: "dashboard.remove-menu", Method: "DELETE", Path: menu, Write: true, Destructive: true, Summary: "解除大屏菜单绑定，保留大屏"},
		{Name: "dashboard-template.list", Method: "GET", Path: templates, Summary: "查询本地大屏模板及设备绑定角色", Query: []string{"page", "pageSize", "keyword", "source", "status"}},
		{Name: "dashboard-template.compatible-devices", Method: "GET", Path: templates + "/:id/compatible-devices", Summary: "按大屏模板角色查询兼容设备，获取 bindingKey 与设备 id"},
		{Name: "dashboard-template.instantiate", Method: "POST", Path: templates + "/:id/instances", Write: true, Summary: "从本地模板创建机房大屏，按 compatible-devices 返回的角色绑定设备", Required: []string{"name"}, Example: `{"name":"机房环境监测","deviceBindings":[` + binding + `]}`},

		{Name: "dashboard-market.list", Method: "GET", Path: bundles, Summary: "搜索市场大屏模板包", Query: []string{"page", "page_size", "keyword", "category", "sort_by"}},
		{Name: "dashboard-market.get", Method: "GET", Path: bundles + "/:bundleKey", Summary: "查看大屏模板包详情"},
		{Name: "dashboard-market.precheck", Method: "GET", Path: bundles + "/:bundleKey/precheck", Summary: "预检模板包的设备角色与兼容性", Query: []string{"version"}},
		{Name: "dashboard-market.download", Method: "POST", Path: bundles + "/download", Write: true, Summary: "下载市场大屏模板及依赖到租户模板库", Required: []string{"bundleKey", "version", "marketToken"}, Example: `{` + bundleFields + `}`},
		{Name: "dashboard-market.install", Method: "POST", Path: bundles + "/install", Write: true, Summary: "安装市场模板包，保存原始 idempotencyKey 供结果查询", Required: []string{"bundleKey", "version", "marketToken"}, Example: `{` + bundleFields + `,"idempotencyKey":"{operationKey}","deviceBindings":[` + binding + `]}`},
		{Name: "dashboard-market.operation", Method: "GET", Path: bundles + "/installation-operations", Summary: "用原始 operationKey 查询安装结果", Query: []string{"operationKey"}},
		{Name: "dashboard-market.installations", Method: "GET", Path: bundles + "/installations", Summary: "查询租户模板包安装记录", Query: []string{"page", "pageSize", "bundleKey", "status"}},
		{Name: "dashboard-market.status", Method: "GET", Path: install, Summary: "按安装 ID 查询模板包安装进度"},
		{Name: "dashboard-market.bind", Method: "PUT", Path: install + "/bindings", Write: true, Summary: "更新已安装模板包的设备角色绑定", Required: []string{"bindingKey", "localDeviceId"}, Example: binding},
		{Name: "dashboard-market.retry", Method: "POST", Path: install + "/retry", Write: true, Summary: "重试失败的安装，installationId 应与路径 ID 相同", Required: []string{"installationId"}, Example: `{"installationId":"{id}","deviceBindings":[` + binding + `]}`},
		{Name: "dashboard-market.compensate", Method: "POST", Path: install + "/compensate", Write: true, Destructive: true, Summary: "清理安装失败产生的资源"},
		{Name: "dashboard-market.analyze", Method: "POST", Path: publication + "/analyze", Summary: "分析大屏引用的设备、字段和模板依赖", Required: []string{"dashboardId"}, Example: `{"dashboardId":"{dashboardID}"}`},
		{Name: "dashboard-market.publish", Method: "POST", Path: publication, Write: true, Summary: "提交大屏商品至市场审核，先分析设备角色", Required: []string{"dashboardId", "bundleKey", "version", "name", "category", "marketToken"}, Example: `{` + bundleFields + `,"dashboardId":"{dashboardID}","name":"机房环境监测","category":"{category}","operationKey":"{operationKey}","deviceRoles":[{"sourceDeviceId":"{deviceID}","bindingKey":"{bindingKey}","displayName":"机房环境仪"}]}`},
		{Name: "dashboard-market.publication-receipt", Method: "GET", Path: publication + "/publication-receipts", Summary: "凭原始 operationKey 查询大屏商品发布回执", Query: []string{"operationKey"}},
		{Name: "dashboard-market.publish-draft", Method: "POST", Path: bundles + "/publish-draft", Write: true, Summary: "将模板和大屏打包并向市场提交草稿", Required: []string{"deviceTemplateIds", "dashboardIds", "bundleKey", "version", "marketToken"}, Example: `{` + bundleFields + `,"deviceTemplateIds":["{deviceTemplateID}"],"dashboardIds":["{dashboardID}"]}`},
	}
}
