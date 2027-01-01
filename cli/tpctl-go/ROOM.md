# 从空白项目接入一台 Modbus TCP 机房环境仪

适用于 tpctl 3.0.0。使用社区统一入口、租户令牌与同租户的 ThingsVis 会话。CLI 可单独使用。独立 MCP 0.3.0 也可以调用同一个 CLI 程序。当前操作会创建并启用设备轮询，会保存禁用的高温告警草稿。apply 不启用规则。新增 arm 单独授权启用，rollback 只撤销本项目的启用。不会下发设备控制指令或自动删除资源。

## 现场准备

1. 管理员确认平台安装了官方 Modbus TCP 1.0.2、已给目标租户授权精确私网 IPv4 和端口、采集端能到达仪表。核实有权限创建物模型、模板、设备、规则和 ThingsVis 大屏。运行时在连接器目录首 100 项查找唯一匹配的主动直连连接器。
2. 只用于下表描述的仪表。每 10 秒读取一次，FC03，大端无符号 16 位，数量为 1。寄存器编号为协议起始地址，遇到 4xxxx 标号先按说明书换算。站号 1–247。阈值单位为摄氏度，允许大于 0 且不超过 100。
3. 通过安全环境注入 TPCTL_BASE_URL 和 TPCTL_TOKEN，或使用 `tpctl login URL --token-stdin`。同时注入 TPCTL_AUX_BASE_URL（与统一入口一致，无尾斜线）和 TPCTL_THINGSVIS_TOKEN。不要传 tenant，不要把令牌粘贴到命令行、项目 JSON 或 AI 会话。远程入口使用 HTTPS。

| 地址 | 标识符 | 换算 | 单位 |
| --- | --- | --- | --- |
| 140 | temperature | × 0.1 | ℃ |
| 450 | humidity | × 0.1 | % |
| 913 | pressure | 原值 | hPa |

## 命令

在独占目录中操作。以下使用 POSIX shell，第一步仅针对新项目，已有配置不要重定向覆盖。

```bash
umask 077
tpctl room init > room-a.json
```

按现场修改以下六个字段。项目代号以小写字母开头，可用小写字母、数字及连字符，长度 3–32。每个项目使用唯一显示名称。

```json
{"project":"room-a","name":"A 区机房","host":"192.168.1.10","port":502,"unitId":1,"highTemperature":30}
```

```bash
tpctl room plan --file room-a.json
# 人工核实地址、寄存器、影响范围和身份后执行
tpctl room apply --file room-a.json --confirm
tpctl room verify --file room-a.json
```

- plan 是离线校验和固定步骤预览，不保证连接、授权或模板兼容。全局 --dry-run 同样不会联网。自动化通过 capabilities 的 workflows、search 机房、schema room.apply 和 examples room.apply 发现任务。
- apply 创建并发布模型、配置模板、启用设备、观察数据、保存并回读禁用告警、绑定大屏。事件型告警契约下，apply 仅建禁用的策略草稿并校验单设备自动化定义；确认 arm 才先启用策略、创建并启用自动化。当已装市场模板无法匹配原生设备时，使用内嵌机房布局在 ThingsVis 的“市场看板”项目中创建，必要时新建该项目。不是已有首页的替换操作。
- verify 不写入业务资源，会调用规则 change-preview。要求三项遥测均来自指定设备且在最近一分钟内，两轮每一项时间都推进。等待上限约 110 秒，网络请求另计。判定还包括模型版本、模板配置、设备引用与启用状态、告警条件与恢复条件、单个设备预览范围（启用后检查启用版本与触发范围）、三张卡片与趋势图绑定。最后应打开 /tv-preview?id=大屏ID 检查实际呈现。数据新鲜不代表仪表校准正确。
- 成功返回 ok=true、stage=verified。resources 给出对象 ID，samples 给出两轮读数，changes 表示本次完成的步骤。再次应用同一项目时预期 changes=[]。读取型任务可启用 TPCTL_READ_ONLY=1。

## 失败后怎样处理

保留项目和同目录的 .state.json 文件，限制为当前用户访问，一同备份。内容包含私网地址或业务 ID，勿公开。各步使用稳定幂等键或记录结果，状态原子替换。相同目录的 apply 互斥。多机多目录没有分布式锁，不要并行部署同一项目。

| 信号 | 操作 |
| --- | --- |
| project_locked，退出 6 | 等待原命令结束。异常退出先核对进程与平台记录，再由操作者处理遗留锁 |
| project_exists，退出 6 | 已有同名模型。恢复原配置及状态，不随意换名重建 |
| telemetry_timeout，退出 8 | 核查设备诊断、插件授权、站号及网络。修复外部条件后使用原文件继续 |
| 入口、租户、配置不一致 | 停止。确认实际登录环境并找回原文件。暂不支持原地修改目标地址和阈值 |
| 大屏创建结果未知或保存中断 | 先查 ThingsVis 项目和已返回 ID。核对数据源和节点，人工修复后再验证。禁止盲目重放，不能保证第三方创建恰好一次 |

部署中断时保留已完成资源以便恢复。告警上线的失败补偿见下节。验收设备会继续轮询。退场时单独确认资源归属和依赖，停止轮询并核实后再按运营流程清理。未经双设备隔离验证，禁止自动启用告警或配置真实通知接收人。

## 通过独立 MCP 操作

仅适用于受信的 POSIX 本机 stdio 进程。设置 THINGSPANEL_ENABLE_ROOM=1、THINGSPANEL_TPCTL_PATH 为真实程序绝对路径、THINGSPANEL_ROOM_DIR 为当前用户独占的 0700 项目目录。THINGSPANEL_ENCORE_BASE_URL、THINGSPANEL_COMMUNITY_BASE_URL、TPCTL_AUX_BASE_URL 指向同一可信入口，配置 THINGSPANEL_TOKEN 和 TPCTL_THINGSVIS_TOKEN。项目文件名为项目代号加 .json，文件与状态权限 0600。

调用 room_plan，输入 `{"project":"room-a"}`。检查返回值，用户明确批准后在同一会话调用 room_apply，传入 project、返回的 plan_hash 和 confirmed=true。失效后重新预览。room_verify 仅需 project。再调用 encore_device_readings，参数为 `{"path_params":{"deviceID":"实际设备ID"},"query":{"latestOnly":true}}`。跨采集周期比较时先按时间对齐。托管 MCP 不开放项目文件或本机执行。


## 开启高温监测与撤回

建议在独立测试项目先验证两台同名指标设备。要求服务支持 trigger_scope，且回读能保留这个字段。新版采用事件型告警策略 + 独立阈值自动化，触发和恢复均需持续 2 秒；状态文件分别保存 alarmId、alarmLinkId 及各自启用版本。旧版 detector 路径保留，不迁移既有规则。旧版仅在 targets 中指定设备的草稿只允许查看，不能用 arm 启用。工具会拒绝外部绑定、默认通知路由、设备或版本发生变化的规则。

如需发送通知，先准备并批准测试通知组，用 `tpctl notifications group GROUP_ID` 核对收件人和修订。**首次部署前**在六个基础字段之外加入 `"notifyPolicyId":"已审核的组ID","notifyRevision":1`，实际版本以平台为准。两项必须同时提供。默认不发送。CLI 检查组已启用、有绑定且修订相符。平台按 ID 在实际投递时解析策略，审批不等于永久冻结收件人。禁止在运行中更改组后继续沿用旧审批。已有项目不支持直接编辑配置换组。

```bash
# 只读联网检查，查看设备、两轮遥测、通知选择和计划
tpctl room arm --file room-a.json
# 用户确认启用及通知影响后
tpctl room arm --file room-a.json --confirm
tpctl --gateway alarms list --policy RULE_ID --subject DEVICE_ID
# EPISODE_ID 是某一告警周期的编号，区别于规则 ID
tpctl room events --file room-a.json --episode EPISODE_ID
# 预览和确认停用
tpctl room rollback --file room-a.json
tpctl room rollback --file room-a.json --confirm
tpctl room rollback --file room-a.json
```

- 触发条件为温度严格大于阈值，恢复条件为小于或等于阈值。单设备范围同时写入 trigger_scope 和 targets。持续高温属于同一周期。确认告警只表示已知悉，不会人为清除告警。
- events 仅接受当前规则、设备、已恢复的同一周期。必须有按序且唯一的 qualified 和 clear。notificationReason 为 disabled 表示没有启用该条通知，queued 表示源端入队。查询到请求时另返回 receipt。核对 intakeStatus、dispatchStatus、deliveryStatus、attemptCount 和 simulated。没有回执时不能推断送达。SMTP 接受不等于用户阅读。
- 启用后保存返回版本，复核规则、通知组和大屏。新版核对策略已发布、有效修订与配置一致；回滚先停自动化再停策略，只按本项目确切版本执行。检查失败会按本次版本尝试停用。activation_rolled_back 表示已停用但上线失败，进程仍非零退出。rollback_required、outcome_unknown 或版本冲突需人工核实，不要盲目重放。启用请求超时且无法确认归属时不会抢占他人规则。停用不会撤销已发通知或删除历史，也不会自动解除正在发生的险情。
- rollback 和 events 只需平台身份，不依赖 ThingsVis 会话。rollback-noop 表示无需再停用。正式验收应另测硬件断线、跨租户和实际通知账号。

独立 MCP 的 room_arm 与 room_rollback 分别以 project 请求联网预览，再向同一个工具提交 project、该操作返回的 plan_hash 和 confirmed=true。不得混用两份计划。room_events 接收 project 和 episode。项目目录、状态和审批规则与上节相同。
