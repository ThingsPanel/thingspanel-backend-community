package main

import "encoding/json"

// Additional user-facing Community routes. Device writes use the native
// command workflow or an explicitly authorized frozen plan.
func communityBusinessOps() []businessOp {
	return []businessOp{
		{Name: "account.self", Method: "GET", Path: "/api/v1/user/detail", Summary: "读取本人资料和所属租户"},
		{Name: "system.version", Method: "GET", Path: "/api/v1/sys_version", Summary: "查看系统版本"},
		{Name: "system.time", Method: "GET", Path: "/api/v1/systime", Summary: "查看服务器时间"},
		{Name: "system.health", Method: "GET", Path: "/api/v1/system/health/status", Summary: "查看系统健康状态"},
		{Name: "system.metrics", Method: "GET", Path: "/api/v1/system/metrics/current", Summary: "读取系统资源指标"},
		{Name: "system.history", Method: "GET", Path: "/api/v1/system/metrics/history", Summary: "读取最近数小时系统指标", Query: []string{"hours"}},
		{Name: "audit.list", Method: "GET", Path: "/api/v1/operation_logs", Summary: "按操作者与时间筛选操作日志", Query: []string{"page", "page_size", "ip", "start_time", "end_time", "username", "method"}},
		{Name: "retention.list", Method: "GET", Path: "/api/v1/datapolicy", Summary: "查询数据保留策略", Query: []string{"page", "page_size"}},
		{Name: "retention.update", Method: "PUT", Path: "/api/v1/datapolicy", Summary: "修改保留天数，缩短期限可能清理历史数据", Required: []string{"id", "retention_days", "enabled", "remark"}, Write: true, Destructive: true, Example: `{"id":"{policyID}","retention_days":365,"enabled":"2","remark":"保留期限调整"}`},
		{Name: "records.events", Method: "GET", Path: "/api/v1/events", Summary: "查看设备事件", Query: []string{"page", "page_size", "device_id", "identify"}},
		{Name: "records.attributes", Method: "GET", Path: "/api/v1/attribute/datas/:id", Summary: "读取设备属性"},
		{Name: "records.attribute-key", Method: "GET", Path: "/api/v1/attribute/datas/key", Summary: "按键筛选设备属性", Query: []string{"device_id", "key"}},
		{Name: "records.attribute-log", Method: "GET", Path: "/api/v1/attribute/datas/set/logs", Summary: "查询属性设置记录", Query: []string{"page", "page_size", "device_id", "status", "operation_type"}},
		{Name: "records.command-log", Method: "GET", Path: "/api/v1/command/datas/set/logs", Summary: "查询指令下发和应答记录", Query: []string{"page", "page_size", "device_id", "identify", "identify_name", "status", "operation_type"}},
		{Name: "records.command-status", Method: "GET", Path: "/api/v1/command/datas/status/:message_id", Summary: "按运行时消息 ID 核对命令结果"},
		{Name: "records.telemetry-log", Method: "GET", Path: "/api/v1/telemetry/datas/set/logs", Summary: "查询遥测设置记录", Query: []string{"page", "page_size", "device_id", "status", "operation_type"}},
		{Name: "records.telemetry-keys", Method: "GET", Path: "/api/v1/telemetry/datas/current/keys", Summary: "查询当前遥测键", Query: []string{"device_id", "keys"}},
		{Name: "records.history", Method: "GET", Path: "/api/v1/telemetry/datas/history/page", Summary: "按毫秒时间段分页查询历史遥测", Query: []string{"page", "page_size", "device_id", "key", "start_time", "end_time"}},
		{Name: "records.stats", Method: "GET", Path: "/api/v1/telemetry/datas/statistic", Summary: "按时间窗口聚合遥测", Query: []string{"device_id", "key", "start_time", "end_time", "time_range", "aggregate_window", "aggregate_function"}},
		{Name: "records.batch-stats", Method: "GET", Path: "/api/v1/telemetry/datas/statistic/batch", Summary: "按位置配对 device_ids 和 keys，多指标重复设备 ID，再查询聚合", Query: []string{"device_ids", "keys", "time_type", "limit", "aggregate_method"}},
		{Name: "automation.runtime", Method: "GET", Path: "/api/v1/automation/runtime", Summary: "查询自动化运行模式"},
		{Name: "northbound.status", Method: "GET", Path: "/api/v1/northbound-source/status", Summary: "读取北向数据源状态"},
		{Name: "protocol.form", Method: "GET", Path: "/api/v1/protocol_plugin/config_form", Summary: "查询协议配置表单", Query: []string{"protocol_type"}},
		{Name: "script.list", Method: "GET", Path: "/api/v1/data_script", Summary: "按设备配置筛选数据处理脚本", Query: []string{"page", "page_size", "device_config_id", "script_type"}},
		{Name: "script.create", Method: "POST", Path: "/api/v1/data_script", Summary: "创建数据处理脚本", Required: []string{"name", "device_config_id", "content", "script_type"}, Write: true, Destructive: true, Example: `{"name":"{name}","device_config_id":"{device_config_id}","content":"{content}","script_type":"{script_type}"}`},
		{Name: "script.update", Method: "PUT", Path: "/api/v1/data_script", Summary: "修改数据处理脚本", Required: []string{"id", "name", "device_config_id", "content", "script_type"}, Write: true, Destructive: true, Example: `{"id":"{id}","name":"{name}","device_config_id":"{device_config_id}","content":"{content}","script_type":"{script_type}","updated_at":"{updated_at}"}`},
		{Name: "script.delete", Method: "DELETE", Path: "/api/v1/data_script/:id", Summary: "删除数据处理脚本", Write: true, Destructive: true},
		{Name: "script.enable", Method: "PUT", Path: "/api/v1/data_script/enable", Summary: "启停指定脚本", Required: []string{"id", "enable_flag"}, Write: true, Destructive: true, Example: `{"id":"{id}","enable_flag":"Y"}`},
		{Name: "service.list", Method: "GET", Path: "/api/v1/service/list", Summary: "按服务类型和名称查询服务", Query: []string{"page", "page_size", "service_type", "search"}},
		{Name: "service.get", Method: "GET", Path: "/api/v1/service/detail/:id", Summary: "读取服务详情"},
		{Name: "service.select", Method: "GET", Path: "/api/v1/service/plugin/select", Summary: "列出设备类型可选的服务", Query: []string{"device_type"}},
		{Name: "service.info", Method: "GET", Path: "/api/v1/service/plugin/info", Summary: "根据服务标识查询插件", Query: []string{"service_identifier"}},
		{Name: "instance.list", Method: "GET", Path: "/api/v1/service/access/list", Summary: "查询接入服务实例", Query: []string{"page", "page_size", "service_plugin_id"}},
		{Name: "instance.operation", Method: "GET", Path: "/api/v1/service/access/operations/:key", Summary: "查询创建接入实例的结果"},
		{Name: "instance.form", Method: "GET", Path: "/api/v1/service/access/voucher/form", Summary: "读取接入凭据表单定义", Query: []string{"service_plugin_id"}},
		{Name: "service.create", Method: "POST", Path: "/api/v1/service", Summary: "创建服务插件", Required: []string{"name", "service_identifier", "service_type"}, Write: true, Example: `{"name":"{name}","service_identifier":"{service_identifier}","service_type":1,"version":"{version}"}`},
		{Name: "service.update", Method: "PUT", Path: "/api/v1/service", Summary: "更新服务插件", Required: []string{"id", "name", "service_identifier", "service_type"}, Write: true, Destructive: true, Example: `{"id":"{id}","name":"{name}","service_identifier":"{service_identifier}","service_type":1,"version":"{version}"}`},
		{Name: "service.delete", Method: "DELETE", Path: "/api/v1/service/:id", Summary: "删除服务插件", Write: true, Destructive: true},
		{Name: "instance.create", Method: "POST", Path: "/api/v1/service/access", Summary: "创建接入实例", Required: []string{"name", "service_plugin_id", "voucher"}, Write: true, Example: `{"name":"{name}","service_plugin_id":"{service_plugin_id}","voucher":"{voucher}"}`},
		{Name: "instance.update", Method: "PUT", Path: "/api/v1/service/access", Summary: "更新接入实例", Required: []string{"id"}, Write: true, Destructive: true, Example: `{"id":"{id}"}`},
		{Name: "instance.delete", Method: "DELETE", Path: "/api/v1/service/access/:id", Summary: "删除接入实例", Write: true, Destructive: true},
		{Name: "menu.create", Method: "POST", Path: "/api/v1/ui_elements", Summary: "创建界面元素", Required: []string{"parent_id", "element_code", "authority"}, Write: true, Example: `{"element_code":"{element_code}","element_type":"{element_type}","parent_id":"{parentID}","authority":"TENANT_ADMIN"}`},
		{Name: "menu.update", Method: "PUT", Path: "/api/v1/ui_elements", Summary: "更新界面元素", Required: []string{"parent_id", "element_code", "authority", "id"}, Write: true, Destructive: true, Example: `{"id":"{id}","element_code":"{element_code}","element_type":"{element_type}","parent_id":"{parentID}","authority":"TENANT_ADMIN"}`},
		{Name: "menu.delete", Method: "DELETE", Path: "/api/v1/ui_elements/:id", Summary: "删除界面元素", Write: true, Destructive: true},
		{Name: "topic.create", Method: "POST", Path: "/api/v1/device/topic-mappings", Summary: "创建主题映射", Required: []string{"device_config_id", "direction", "source_topic", "target_topic", "name"}, Write: true, Example: `{"device_config_id":"{device_config_id}","direction":"up","source_topic":"{source_topic}","target_topic":"{target_topic}","name":"温度上报"}`},
		{Name: "topic.update", Method: "PUT", Path: "/api/v1/device/topic-mappings/:id", Summary: "更新主题映射", Write: true, Destructive: true, Example: `{"device_config_id":"{device_config_id}","direction":"up","source_topic":"{source_topic}","target_topic":"{target_topic}"}`},
		{Name: "topic.delete", Method: "DELETE", Path: "/api/v1/device/topic-mappings/:id", Summary: "删除主题映射", Write: true, Destructive: true},
		{Name: "topic.list", Method: "GET", Path: "/api/v1/device/topic-mappings", Summary: "查看设备配置的主题映射", Query: []string{"device_config_id"}},
		{Name: "menu.list", Method: "GET", Path: "/api/v1/ui_elements", Summary: "查询界面元素", Query: []string{"page", "page_size"}},
		{Name: "menu.tree", Method: "GET", Path: "/api/v1/ui_elements/menu", Summary: "查看菜单结构"},
		{Name: "menu.select", Method: "GET", Path: "/api/v1/ui_elements/select/form", Summary: "查看可选父菜单"},
		{Name: "dictionary.list", Method: "GET", Path: "/api/v1/dict", Summary: "查询字典列表", Query: []string{"page", "page_size", "dict_code"}},
		{Name: "dictionary.enum", Method: "GET", Path: "/api/v1/dict/enum", Summary: "按语言查询枚举", Query: []string{"dict_code", "language_code"}},
		{Name: "dictionary.languages", Method: "GET", Path: "/api/v1/dict/language/:id", Summary: "查询字典翻译"},
		{Name: "dictionary.protocols", Method: "GET", Path: "/api/v1/dict/protocol/service", Summary: "查看协议服务菜单", Query: []string{"language_code"}},
		{Name: "dictionary.column-create", Method: "POST", Path: "/api/v1/dict/column", Summary: "添加字典列", Required: []string{"dict_code", "dict_value"}, Write: true, Example: `{"dict_code":"{dict_code}","dict_value":"{dict_value}"}`},
		{Name: "dictionary.column-delete", Method: "DELETE", Path: "/api/v1/dict/column/:id", Summary: "删除字典列", Write: true, Destructive: true},
		{Name: "dictionary.language-create", Method: "POST", Path: "/api/v1/dict/language", Summary: "添加字典翻译", Required: []string{"dict_id", "language_code", "translation"}, Write: true, Example: `{"dict_id":"{dict_id}","language_code":"{language_code}","translation":"{translation}"}`},
		{Name: "dictionary.language-delete", Method: "DELETE", Path: "/api/v1/dict/language/:id", Summary: "删除字典翻译", Write: true, Destructive: true},
		{Name: "plan.preview", Method: "POST", Path: "/api/v1/command/datas/plans/preview", Summary: "仅限启用命令计划的部署。冻结命令计划，未授权、不下发", Required: []string{"device_id", "identify"}, Write: true, Destructive: true, Example: `{"device_id":"{device_id}","identify":"{identify}","value":"{\"value\":1}"}`},
		{Name: "plan.authorize", Method: "POST", Path: "/api/v1/command/datas/plans/:plan_id/authorize", Summary: "仅限启用命令计划的部署。授权已核对的命令计划，不下发", Required: []string{"plan_hash"}, Write: true, Destructive: true, Example: `{"plan_hash":"{plan_hash}"}`},
		{Name: "plan.submit", Method: "POST", Path: "/api/v1/command/datas/plans/:plan_id/submit", Summary: "仅限启用命令计划的部署。提交已授权计划，重试必须复用请求体内的 idempotency_key", Required: []string{"plan_hash", "authorization_id", "idempotency_key"}, Write: true, Destructive: true, Example: `{"plan_hash":"{plan_hash}","authorization_id":"{authorization_id}","idempotency_key":"{idempotency_key}"}`},
	}
}

// Plan endpoints return their own object instead of the v1 code/data envelope.
func planVerdict(name string) func([]byte) *apiError {
	return func(raw []byte) *apiError {
		var result struct {
			ID      string `json:"plan_id"`
			Hash    string `json:"plan_hash"`
			Auth    string `json:"authorization_id"`
			Message string `json:"message_id"`
			Status  string `json:"status"`
		}
		if json.Unmarshal(raw, &result) == nil && ((name == "plan.preview" && result.ID != "" && result.Hash != "") ||
			(name == "plan.authorize" && result.Auth != "" && result.Status == "authorized") ||
			(name == "plan.submit" && result.Message != "" && result.Status == "accepted")) {
			return nil
		}
		return &apiError{Code: "invalid_response", Message: "未取得有效的命令计划回执", ExitCode: exitError}
	}
}
