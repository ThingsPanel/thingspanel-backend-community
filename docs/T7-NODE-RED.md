# Node-RED 受管集成

Node-RED 按需启用，独立运行。仅向可信租户管理员开放编辑器。流程编辑者能使用运行环境提供的网络和设备凭据。不要让多个租户共享一个运行环境。

- [运行环境与部署](https://github.com/ThingsPanel/thingspanel-node-red)
- [节点与示例](https://github.com/ThingsPanel/node-red-contrib-thingspanel)
- [市场入口](https://r.thingspanel.cn/marketplace/plugins/integration/node-red)

## 管理与访问

资源中心 → 应用集成 → Node-RED → 本地管理。安装并启用后，有权用户在自动化 → Node-RED 打开 /automation/node-red。菜单、面包屑和页签使用本地节点连线图标。受管模式每次进入或刷新时重新 POST /api/v1/applications/node-red/session，将一次性地址仅用于 iframe，不写入平台路由。编辑器独立运行，离开前应部署需要保留的更改。外部实例须允许平台嵌入，HTTPS 平台应配置 HTTPS 编辑器并代理 WebSocket。

当前每套后端与 Agent 绑定一个租户。后端配置 TP_NODE_RED_MANAGED=true、TP_NODE_RED_TENANT_ID、TP_NODE_RED_EDITOR_URL、NR_SSO_SECRET_FILE、TP_NODE_RED_AGENT_SOCKET、TP_NODE_RED_AGENT_TOKEN_FILE。安装器预置离线包与 SSO 密钥，后端与安装代理共享 TP_API_KEY_FILE 绝对路径，首次安装由后端生成实例密钥，升级验证并复用现有密钥，配置 TP_NODE_RED_MANAGER、NR_INSTANCE_ID（tp-nr- 加租户 ID 的 SHA256 前 16 个十六进制字符）、NR_PORT、NR_STATE_ROOT、TP_PLATFORM_URL、TP_API_KEY_FILE、NR_SSO_SECRET_FILE。管理操作经 Unix socket 和令牌交给 Agent 的 /v1/applications/node-red。POST /api/v1/applications/node-red/{install,upgrade,uninstall} 中卸载必须传 {"keepData":true}。设备属性写入另用 TP_PROPERTY_DEVICES 限定范围，命令授权独立。写入受理后以设备回报核对结果。

## 0.1.4 · 通知中心

入口统一为「自动化 → Node-RED」。在画布中添加 ThingsPanel 的「通知中心」节点，选择平台，下拉选择已发布的直接通知策略，旧流程继续使用保存的策略 ID，并设置标题。上游传入纯文本 msg.payload，事件标识取 msg._msgid。示例 examples/notification.json 默认手动触发。先使用隔离测试组核实内容和收件范围，再接入业务流程。

- 复用原生自动化桥（GOTP_AUTOMATION_MODE=native，配置 GOTP_AUTOMATION_BASE_URL、GOTP_AUTOMATION_TOKEN、GOTP_AUTOMATION_DEPLOYMENT_ID）。通知服务令牌只留在 Encore。成功返回 notificationId 表示受理，送达结果以通知中心为准。403 表示无权调用，409 事件冲突，422 策略拒绝，502 结果未知，503 服务不可用。策略类型须为 direct。进入编辑器时以当前管理员权限读取通知中心的可用策略，GET /api/v1/applications/node-red/notification-policies 仅返回本租户已发布可用的直接策略名称和 ID。受管模式默认复用实例密钥，发送时校验启用状态与租户。可用 TP_NODE_RED_NOTIFY_GROUPS 进一步限制策略。旧版手工授权模式下 TP_NODE_RED_NOTIFY_KEY_SHA256 填入该实例专用 API Key 去掉文件尾换行后的 SHA-256 小写十六进制摘要，TP_NODE_RED_NOTIFY_GROUPS 为逗号分隔的授权策略 ID。未配置时拒绝提交。禁用菜单不会撤销 API Key，需要撤权时撤销专用密钥或移除授权组。
- POST /api/v1/applications/node-red/notifications 使用 x-api-key。JSON 包括 groupId、subject、text 和 eventId，分别限制 128、120、2000、128 个字符。可用组还需符合通知中心自身的 ID 限制。服务按部署、租户、组和事件标识去重。Redis 固定首次请求时间 24 小时，通知中心按相同事件和内容去重，同一事件改内容返回 409。新的一次手动点击将产生新事件。
- 返回 data.status=accepted 和 data.eventId 表示通知中心已创建投递任务。节点上方输出受理结果，下方输出输入错误或未确认。超时先核对通知中心记录，避免重复触发。后端通过既有来源事件接口交接，无需在流程里保存管理员登录令牌。接收端实际投递仍以通知中心记录为准。
