# 迁移旧版 tpctl-mcp

原有 Go 自动化适配器已退役。使用 [ThingsPanel MCP v0.2.0](https://github.com/ThingsPanel/thingspanel-mcp/tree/v0.2.0) 的 `thingspanel-mcp --transport stdio`。按正式版说明配置 `THINGSPANEL_ENCORE_BASE_URL` 和 `THINGSPANEL_TOKEN`，并在客户端刷新工具列表。CLI 用户使用 [tpctl](../tpctl-go)。

下表按方法和路由匹配。工具名、参数结构和写入确认要求有变化，请依据 tools/list 重新绑定参数。请勿直接重放旧写请求。历史安装可从变更前的 Git 版本恢复。

| 旧工具 | 正式工具 |
| --- | --- |
| `list_rules` | `encore_rules_list` |
| `get_rule` | `encore_rule_get` |
| `validate_rule` | `encore_rule_validate` |
| `preview_rule_change` | `encore_rule_preview` |
| `create_rule` | `encore_rule_create` |
| `update_rule` | `encore_rule_update` |
| `set_rule_enabled` | `encore_rule_enable` |
| `delete_rule` | `encore_rule_delete` |
| `simulate_rule` | `encore_rule_simulate` |
| `explain_rule` | `encore_rule_explain` |
| `run_rule` | `encore_rule_run` |
| `list_runs` | `encore_rule_runs` |
| `get_run` | `encore_run_get` |
| `list_bindings` | `encore_bindings_list` |
| `attach_binding` | `encore_binding_add` |
| `detach_binding` | `encore_binding_remove` |
| `device_automation` | `encore_device_effective_rules` |
| `list_alarms` | `encore_alarms_list` |
| `ack_alarm` | `encore_alarm_ack` |
| `list_blueprints` | `encore_blueprints_list` |
| `export_bundle` | `encore_bundle_export` |
| `preview_bundle` | `encore_bundle_preview` |
| `import_bundle` | `encore_bundle_import` |
