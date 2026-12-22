# AI 助手操作指南

## 查找和预演

用 `tpctl search 关键词` 检索，先选符合任务的读操作。运行 `tpctl schema 名称` 查看参数和服务要求。名称可以是 CLI 命令或 MCP 工具名。读写均以指定服务的真实响应为准。

```bash
tpctl search 机房
tpctl schema dashboard-template.instantiate
tpctl schema community_dashboard_template_instantiate
tpctl examples schedule.create
tpctl --dry-run invoke encore_device_list --arguments - <<'JSON'
{"query":{"page":1,"pageSize":5}}
JSON
```

清单工具接受两种输入。使用 `tpctl invoke TOOL` 后接 CLI 参数，或紧跟 `--arguments FILE` 读取 MCP 参数对象。用 - 表示标准输入。参数文件不能指定服务器、选择其他身份、传本地文件路径或注入额外请求头。17 个聚焦工具名仅映射到 CLI 语法，文件操作仍使用受限的本地上传、下载命令。CLI 返回自身的响应格式。不要假设 MCP 输出结构或全部默认值与 CLI 一致。

- 原生接口按 schema 的要求传入 idempotency_key 和 if_match。沿用同一次操作的键和原始强 ETag。涉及 request_id 时，显式提供的值必须与幂等键一致。
- `invoke` 写入及下载到本机文件需要 --confirm。参数文件内的 confirmed 不能授权写入。开启 TPCTL_READ_ONLY=1 可阻止平台写命令。请在用户确认目标、影响和范围后才添加 --confirm，不要把 --confirm 写进通用自动化模板。
- `encore_rule_enable` 同时承载启用和停用。使用 `tpctl invoke encore_rule_enable disable RULE_ID --version VERSION --dry-run`。参数文件模式也要在工具名后指定 enable 或 disable，正文 enabled 须与动作一致。
- 遇到超时或写入结果未知，先查询资源或操作状态。插件安装支持可选的 --idempotency-key，不能假定正在执行的安装会被安全重放。先查询 plugin list 和 plugin get。
- `--dry-run` 不请求服务。不能验证业务权限、资源状态或确认实际结果。未验证告警执行范围前不启用高温告警。

## 机房环境监测

| 目标 | 典型命令 | 核对事项 |
| --- | --- | --- |
| 确认身份 | `tpctl whoami`、`tpctl doctor` | 选定租户，确认原生设备列表可读 |
| 检查 Modbus 插件 | `tpctl plugin catalog`、`tpctl plugin list` | 平台管理员查看。已安装时避免重复安装 |
| 核实模板 | `tpctl template list`、`tpctl template get TEMPLATE_ID` | 核对 FC03、地址、倍率、采集周期与已发布物模型 |
| 查看数据 | `tpctl device readings DEVICE_ID` | 连续两轮读取三项值并对比 observedAt |
| 排障 | `tpctl device diagnostics DEVICE_ID --recentFailureLimit 5` | 时间范围最多 31 天。状态历史仅支持 from |
| 预览定时任务 | `tpctl examples schedule.preview`、`tpctl schedule preview --file plan.json` | 对照实际时区与未来执行时间，不保存 |
| 选择大屏模板 | `tpctl dashboard-template list`、`tpctl dashboard-template compatible-devices TEMPLATE_ID` | 机房模板和设备 ID 类型不同。按返回的 bindingKey 选设备 |
| 创建前检查 | `tpctl dashboard-template instantiate TEMPLATE_ID --file bindings.json --dry-run` | 先核对设备与角色，再确认写入。完成后以面板实际显示为准 |

平台界面的首页看板使用 board。ThingsVis 绑定菜单使用 dashboard。基于已安装模板创建大屏使用 dashboard-template。市场包使用 dashboard-market。CLI 未提供自由编辑 ThingsVis 画布节点的能力。

## 账号与环境

社区扩展通过平台用户身份调用固定 /api/v1 路径，服务端决定权限。用户、角色关联的 add 为追加，replace 为全量替换，clear 为清空。先读取 user roles 或 role permissions。user update 不支持修改密码。账号创建的密码只通过受保护输入传入。禁止将令牌写入命令历史、截图或模型提示词。

部分操作需要独立的授权信息。TPCTL_AUX_BASE_URL 须与平台入口完全匹配，不含结尾的 /。配置 TPCTL_THINGSVIS_TOKEN 用于模板实例化、发布和依赖分析。市场发布回执使用 TPCTL_MARKET_TOKEN。请求体要求 marketToken 或 market_token 的操作仍需通过受保护的文件或标准输入传值。内置脱敏不能替代审查日志和业务数据。

## 共用清单与可选服务

| 来源 | 范围 | 默认状态 |
| --- | --- | --- |
| ThingsPanel MCP v0.2.0 的 encore_manifest.json | 155 个接口，含 20 个北向接口 | 北向关闭，部署后才设 THINGSPANEL_ENABLE_NORTHBOUND=1 |
| MCP 聚焦工具 | 17 个便捷工具名 | 按发布版的原生设备开关注册 |
| CLI 导出的 community_manifest.json | 82 个社区 V1 业务接口 | 独立 MCP 候选版设置 THINGSPANEL_ENABLE_COMMUNITY=1 并指定 THINGSPANEL_COMMUNITY_BASE_URL 后启用，托管模式禁用 |
| 旧设备兼容命令 | 18 个 V1 接口 | 仅保留给已有 CLI 脚本 |

独立 MCP 使用 THINGSPANEL_ENCORE_BASE_URL 和 THINGSPANEL_TOKEN。社区统一入口可设置 THINGSPANEL_ENCORE_GATEWAY=1。直连服务不设此开关。CLI 登录的环境自动路由，直接使用地址时加 --gateway。两个程序不共享凭据文件。

维护者在本目录运行以下离线核对。Encore 清单来自 ThingsPanel/thingspanel-mcp，版本 ab58774，许可见 MCP-LICENSE。新社区工具由 CLI 导出，两个程序运行时均不依赖对方。同步后审查路径、风险、权限和新增字段，执行两边的测试。

```bash
tpctl capabilities --export-community > community.new.json
python3 check_mcp.py "$(command -v tpctl)" "$MCP_REPO"
```
