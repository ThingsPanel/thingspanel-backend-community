# tpctl 3.0.1-dev

适配社区版 v1.4.11。Mac 原生包设置 `TPCTL_BASE_URL=http://127.0.0.1:54817` 和 `TPCTL_GATEWAY=mac`，仅自动化路径追加 /automation-core，原生资源直接走 /api/v2。该包未部署通知服务，通知操作会在本地返回 service_unavailable。Linux Docker 仍使用 `--gateway`，请取消 TPCTL_GATEWAY。

新增 [Modbus 机房任务](ROOM.md)，从空白物模型到实时大屏、告警、恢复与上线回滚。可先运行 `tpctl room --help`。另见[独立 AI 实测文章](ROOM-ARTICLE.md)。

[第二阶段操作指南](MCP.md) 涵盖 MCP 参数复用、机房工作流、社区扩展与跨仓库验证。

ThingsPanel 社区版命令行，适用于终端、AI 助手和自动化脚本。运行不依赖 Python、MCP 或本地源码。

## 安装与首次使用

使用 Go 1.22 或更新版本，在本目录执行 `go install .`，将 Go 的 bin 目录加入 PATH。也可用 `bash package.sh OUTPUT_DIR` 生成 macOS、Linux、Windows 的 amd64 与 arm64 程序。校验 SHA256SUMS 后将本机版本改名为 tpctl 或 tpctl.exe。构建不会上传或发布。

```bash
tpctl version
tpctl capabilities --json
tpctl search 设备离线
tpctl search Modbus
tpctl schema device.create
tpctl examples template.create
tpctl device list --help
```

上述命令全部离线。操作目录以命令语义去重，启用与停用规则共用一条路由。注册不代表部署、授权或业务成功。使用 `data.operation.gateway_path` 查看社区代理路径，`data.argv_template` 为不含程序名的参数数组，执行前替换占位符。请求体定义有 OpenAPI 和部分字段两种来源，详见 `body_schema_status`。响应定义按 HTTP 状态码列在 `response_schemas`。实时权限、插件配置、版本和资源存在性由服务器裁定。

## 登录与隔离

```bash
tpctl login https://iot.example.com --name lab --token-stdin < token.txt
tpctl context list
tpctl context use lab
tpctl whoami
tpctl doctor
tpctl device list --page-size 5
tpctl logout lab
```

令牌来自已授权的社区登录会话。用管道或受保护的文件提供，不要写入提示词、命令历史或仓库。只允许 HTTPS，本机回环可用 HTTP。登录先验证身份再保存。doctor 另验证原生设备列表，不能证明其他服务可用。logout 移除本机记录，服务端令牌仍按原有效期管理。

登录记录以明文保存在系统用户配置目录下的 tpctl/contexts.json，可用 TPCTL_CONFIG_DIR 指定独立目录。Unix 文件权限 0600，Windows 依赖用户目录 ACL。共享机器建议仅使用临时环境变量。显式地址、令牌或租户覆盖时不混用已保存的登录信息。若登录后仍在旧环境，检查 TPCTL_BASE_URL、TPCTL_TOKEN、TP_AUTH_TOKEN 和 TPCTL_TENANT。

保存的环境默认走社区网关。直接使用环境变量或 --base-url 时沿用服务原路径，访问社区统一入口需另加 --gateway。网关模式对自动化和部分原生资源使用 /automation-core 前缀，不自动切换地址重试。资产服务需另行部署。旧版 devices、device-templates、device-groups 走 V1，原生 device、template、group、operation 走 V2，native-* 为原生别名。新脚本优先单数命令。

## AI 操作与机房监测

对只读任务可设置 `TPCTL_READ_ONLY=1`，拦截被标记为有副作用的业务命令。该开关只约束当前进程，权限隔离请使用服务端只读身份。设备返回值、调试日志和模板描述按不可信数据处理。不要把凭据、控制请求或完整日志发给模型。

```bash
# 下列两步只生成和检查请求，目标必须为新文件
tpctl examples device.create | jq '.data.example_body' > device.json
tpctl --dry-run --idempotency-key room-example-001 device create --file device.json
```

--dry-run 不发送请求，不回显输入正文。它检查命令参数、构造请求，并对有 OpenAPI 定义的 JSON 请求检查顶层必填字段。不验证字段值、嵌套约束、实际设备地址、权限和冲突。输出中 sent 为 false。上传只检查文件类型和大小，下载不创建文件。

1. 确认已安装 Modbus TCP 1.0.2，已发布温度、湿度、气压物模型，租户已获目标 IP 和端口的读取授权。
2. 用 `tpctl template list` 查找已有模板，或参考 `tpctl examples template.create`，以 `provider list` 和 `thingmodels versions MODEL_ID` 的实际结果替换配置。示例按 FC03 读取 140、450、913，前两项乘 0.1。核对实际寄存器表后再创建。
3. 将 device.json 内 templateId、host、port 和 unitId 替换为实际值。确认目标后执行 `tpctl --idempotency-key UNIQUE_REQUEST_ID device create --file device.json`。新意图使用新键，结果未知先查状态，只有服务端支持时才用原键和相同条件重试。
4. 用 `tpctl device get DEVICE_ID` 核对模板。间隔一个以上采集周期运行两次 `tpctl device readings DEVICE_ID`，确认三项值、单位及每项 observedAt 递增。首次数据有延迟，不能据此重复创建设备。异常时用 `device runtime` 和 `device diagnostics`。
5. 告警先使用 `rules validate` 和 `rules simulate`。已发现部分部署的实际触发范围可能超过预览，核验前不要启用。通知提交只说明请求已接收，送达需查 `notifications deliveries`。

更新或删除前用对应资源的读取命令和 `--save-etag etag.txt` 保存强 ETag，写命令用 `--if-match-file etag.txt`。管理状态使用 device administrative-state 的 ETag。凭据和状态可能包含敏感信息，请限制文件权限。

## 兼容旧脚本

| 旧命令 | 现在的等价写法 | 说明 |
| --- | --- | --- |
| `tpctl automations create --file r.json` | `tpctl rules create --file r.json` | 请求体、路径、校验完全一致 |
| `tpctl automations list` | `tpctl rules list` | 输出结构一致 |
| `tpctl automations switch <id> [--off]` | `tpctl rules enable\|disable <id>` | 同一端点 `POST /v1/rules/:id/enabled` |
| `tpctl automations delete <id>` | `tpctl rules delete <id>` | 被引用时同样 412 并点名 |

## 退出码

脚本判断结果不该读中文，所以退出码是契约的一部分：

| 码 | 含义 |
| --- | --- |
| 0 | 成功 |
| 1 | 服务端拒绝，且无法归类 |
| 2 | 命令行本身写错了（未知标志、缺参数、文件读不了） |
| 3 | 不存在 |
| 4 | 参数或校验失败 |
| 5 | 未认证 / 无权限 |
| 6 | 冲突（版本冲突、预览过期、已存在、导入需 resume） |
| 7 | **结果未知**：请求没拿到响应，可能已经生效 |
| 8 | 服务不可用或超时 |

`7` 是刻意与 `1` 分开的。一次写入超时之后，唯一诚实的说法是"不知道"，而不是
"失败了"——说成失败会让人再点一次，然后灯开了两次。

## JSON

优先判断退出码。原生设备元数据成功时直接返回服务端 JSON，其他业务命令默认使用 CLI 信封。帮助和版本为文本。错误示例见下方。

```json
{
  "ok": false,
  "command": "rules.update",
  "request_id": "tpctl-1793009580031307000-b4eccb2e",
  "error": {
    "code": "failed_precondition",
    "app_code": "preview_stale",
    "message": "预览与当前内容不再一致，请重新预览再保存",
    "fields": [{"field": "bindings", "code": "binding_incompatible", "message": "…"}],
    "http_status": 412,
    "exit_code": 6,
    "retryable": true
  }
}
```

- `code` 是 gRPC 风格的大类，`app_code` 是我们自己的细分码（`preview_stale`、
  `binding_incompatible`、`referenced_by_rules`、`import_not_resumed`…）。
- `fields` 指出**哪个输入**错了，表单可以直接标红，脚本不必解析句子。
- 人读的部分同时在 stderr，所以交互使用不会只看到 JSON。
- `--raw` 只输出服务端原始 body，`--compact` 输出单行。

## 幂等

原生设备写入按 schema 的 idempotency 要求提供显式键。传统自动化写操作可按请求内容派生幂等键。V1 设备写入不保证幂等。退出码 7 表示结果未知，禁止盲目重放。

## 常用

```bash
# 发现能力
tpctl blueprints list

# 先校验、再预览、最后带令牌保存
tpctl rules validate --file rule.json
tpctl rules preview  <id> --file rule.json
tpctl rules update   <id> --file rule.json --version 3 --preview-token pv1:...

# 模拟（无副作用）与真实执行是两条命令、两个端点
tpctl rules simulate <id> --samples samples.json
tpctl rules run      <id> --device dev-1

# 排障
tpctl rules runs   <id> --status failed,expired --limit 20
tpctl runs  get    <runId>
tpctl rules explain <id> --device dev-1 --from 2026-10-01T00:00:00Z

# 资源包
tpctl --raw bundles export --rules r1,r2 --key door-left-open --version 1 > pkg.json
tpctl bundles preview --file pkg.json --role door=dev-1,dev-2 --slot on-call=pol-1
tpctl bundles import  --file pkg.json --role door=dev-1,dev-2 --slot on-call=pol-1
```

## 环境

| 变量 | 作用 |
| --- | --- |
| `TPCTL_BASE_URL` | 服务地址（默认 `http://localhost:4000`） |
| `TPCTL_TOKEN` | 访问令牌（也接受 `TP_AUTH_TOKEN`） |
| `TPCTL_TENANT` | 租户（可选） |

## 开发验证

在本目录运行 `go test ./...` 和 `go vet ./...`。单元测试使用本地模拟 HTTP 及隔离配置，全目录预演检查不会发送请求。真实集成需要隔离环境，避免对正在压测的实例运行。

内嵌契约来自仓库的设备元数据与通知 OpenAPI。普通构建直接使用已跟踪文件。维护者更新契约时需安装 PyYAML、jsonschema 并执行 `go generate .`。默认读取工作树，复现本版本请使用 `TPCTL_SPEC_REF=dec6f569002c7df2b27c3fdf2410416978efc5be go generate .`，需要本地已有对应 Git 对象。生成后检查差异和测试。

## 社区版 v1.4.11 的业务联调

下面的顺序适用于独立进程连接 Docker 网关。MCP 的写操作要传 `confirmed=true`，CLI 写操作要显式加 `--confirm`。同一请求重试要保持请求体和幂等键不变。若响应是 `unknown`，先查设备实际状态和命令记录，避免重复执行。

| 业务 | MCP | tpctl |
| --- | --- | --- |
| 联系人、接收人组 | `encore_notify_contact_create`、`encore_notify_recipient_group_create` | `notify.contact-create`、`notify.recipient-group-create` |
| 模板试算、发布 | `encore_notify_preview`、`encore_notify_publish` | `notify.preview`、`notify.publish` |
| 通知实例、策略 | `encore_notify_instance_create`、`encore_notify_policy_publish` | `notify.instance-create`、`notify.policy-publish` |
| 告警和联动 | `encore_rule_create`、`encore_alarms_receipt` | `rules.create`、`alarms.receipt` |
| 命令和状态回读 | `encore_device_command_send`、`encore_device_command_get`、`encore_device_readings` | `device.execute`、`device.command`、`device.readings` |
| 运行统计、计算字段 | `encore_device_cumulative`、`encore_calc_preview` | `device.cumulative`、`calc.preview` |
| 批量聚合 | `community_records_batch_stats` | `records.batch-stats` |

1. 部署时用修复后的社区安装器执行数据库准备并重建 encore-api。只有旧镜像及旧配置时，控制可能返回 unknown，统计或回执可能报 503。安装器创建独立的命令写入账号及两种回执读账号。禁止把数据库密码、SMTP 密码或设备凭据放进示例或提交记录。
2. 先启用 MQTT 网关并确认在线。带模板的子设备先创建为未绑定状态。读取 `gateway-membership` 的 ETag，再用 `encore_device_gateway_set` 或 `device bind-gateway` 同时设置 gatewayId 和 subdeviceAddress。确认 activationState 为 active，并核对实际上报。已有设备不得自动解绑。
3. 用租户管理员创建联系人和接收人组。以 `{"eventType":"alarm","channel":"email","title":"{{subject}}","text":"{{text}} / {{alarmId}}"}` 预览，创建模板时再加 name。发布时传 channel 和 expectedVersion。创建通知组时，recipientSource 用 recipientGroup 并传 recipientGroupId，contentBinding 用 templateVersion 并传 templateVersionId。客户端自动发送版本头。发布策略后将组 ID 写入告警策略的 notify_policy_id，并用自动化规则绑定触发与恢复阈值。
4. 按 episode 和 transition ID 读取通知回执，再按 deliveryId 查询投递详情。SMTP 的 accepted 表示邮件服务器已接收。deliveryStatus 为 unsupported 时仍需查收件端。测试发送会真的投递，先核对目标。
5. 命令用当前物模型快照 ID。对照设备应答与最新遥测，区分 acknowledged、failed、timed_out、unknown。计划授权另受服务端功能开关控制。聚合查询的 device_ids、keys 按位置一一对应。同设备查多个键时重复设备 ID。历史时间用毫秒。计算字段试算在 samples 与 deviceID 之间选一种输入。

独立 MCP 进程可设置 `THINGSPANEL_ENABLE_COMMUNITY=1` 和可信的 `THINGSPANEL_COMMUNITY_BASE_URL` 启用 v1 扩展。托管进程不开放该扩展。清单共 219 项 Encore 和 144 项社区扩展，包含条件启用的接口。实际可用性取决于部署、插件和账号权限。
