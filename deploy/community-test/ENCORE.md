# 社区 Encore 测试服构建与部署

包含构建或运行相关变更的 `main` 推送通过校验和构建后，自动走社区测试服的联合部署流程。文档和镜像发布专用路径沿用 `deploy.yml` 的排除规则。需要手动部署时，运行 `deploy.yml`，选择 `main` 并启用 `deploy_to_test`。原生服务单独发布可使用 `deploy-encore.yml` 的 `deploy_runtime`。需要同时更新 社区 API 时使用联合部署。

运行服务替换前先执行只读 `rollout_preflight.py`，检查新的 `relational.*` 配置、原生服务托管、资源库映射和存量设备迁移的必要条件。失败时不停止业务进程，也不切换前端。前端使用同一服务器检查器；检查器通过不代表完整迁移对账已经完成。

仅启用新设备、保留旧库且暂不迁移旧设备时，服务器可显式配置私密文件 `/opt/tp-community-actions/rollout-mode.private.json`（普通文件，权限 `0600`）：`{"mode":"new-devices-preserve-legacy","source_database":"ThingsPanel","native_database":"实际 device_metadata 映射的物理库名","legacy_data_preserved":true}`。此模式仍检查所有服务、资源库配置和原生记录完整性，但不要求旧记录数量匹配或全量迁移验收；报告明确标记 `legacy_data_migrated=false`，旧数据保持原库，不代表新界面可访问旧设备。缺失该文件时仍执行原有严格全量迁移检查；无效文件、错误数据库身份或非私密权限均阻止发布。

`upgrade_rehearsal.py` 用导出的一致性快照备份源库，并恢复到新建的隔离库核对表记录数及关键表摘要；归档和敏感日志只保存在服务器私密目录。`metadata_upgrade_inventory.py` 核对身份和引用，`upgrade_identity_plan.py` 对照已有物模型标识生成租户对应表，`upgrade_quarantine.py` 仅归档明确批准的异常。以上步骤均不修改源业务记录、不切换应用，也不等于设备转换完成。所有遗留非 UUID 租户都必须核对完整标识映射，不得使用字符截取或兼容双查。

`upgrade_platform_config.py` 将 `db.psql` 转换为新资源配置的私密候选文件，同时保留原文件。数据库、凭据、连接池及其他业务配置保持原值，`dbname` 和毫秒单位的 `slow_threshold` 分别映射到 `database` 和 `slow_threshold_ms`。已有新配置或未知旧选项会停止转换；该工具不替换生效文件、不重启服务。切换前还要核对进程环境变量覆盖及连接连通性。

CI 以同一提交构建 社区 API、Broker 和 Encore，打包源码、镜像、通知转换工具及校验清单。47 导入 Action 的镜像包，Encore 与通知核心共用镜像。测试主线无需发布正式版镜像。迁移 SQL 使用 LF 换行。

服务器从 `/opt/tp-community-main-20261028/compose.encore.private.json` 读取现有环境，自动接线安装级通知身份，并更新 `encore-api` 与 `notification-core` 的镜像。资源库 `device_metadata`、`automation`、`notification`、`file_storage`、`connector_runtime` 先检查历史迁移校验和与版本，再执行新增 up 迁移。启用市场安装时另需 `market_install`。应用 schema 迁移不会自动把旧社区设备、模板和分组转换进原生库。

发布前用独立 PostgreSQL 测试库验证通知离线升级。发布后核验运行镜像、健康接口和匿名请求拦截。独立验收租户登录后检查物模型、通知组、发布状态、默认策略和规则列表。成功记录位于 `/opt/tp-community-actions/encore-releases/<提交号>/deployment.json`。编译和命令错误保留在该目录的私有日志中。

## 47 首次升级通知

由 `deploy.yml` 调用 `deploy-encore.yml`。首次必须联合部署。后端和原生服务共用部署锁，成功后再推送前端 `master`。预留停服窗口，核对结果未知的通知、平台验证码邮箱与插件白名单。

1. 校验产物、资源库和安装身份。暂停 Encore、通知核心和 社区 API。检查社区发件箱、自动化通知和投递队列，存在在途任务或待回执投递就停止。历史未知结果保留，禁止自动重放。
2. 在 `/opt/tp-community-main-20261028/notification-before-*/` 备份社区、通知和自动化库，用 `pg_restore --list` 检查归档目录。执行增量迁移，按路由、默认策略、启用的组别名和未删除规则收齐租户。所有租户都通过[离线工具](../../encore-api/cmd/notification-cutover/README.md)预检后，才切换 社区 API 和 Broker。
3. 再核对来源，逐租户导入发布和默认策略、转换规则。核对发布版本、用途、规则内容、启停与修订。启动新版原生服务，验收通过后结束首次升级。停用规则的待重选 ID 仅保留在私有记录。

进度保存在同目录 `notification-cutover.private.json`，权限 `0600`。预检失败会尝试恢复旧进程，已执行的增量建表不会自动撤销。进入以下阶段后禁止手动启动旧版本或删除进度文件。

| 阶段 | 重试行为 |
| --- | --- |
| `applying` | 保持两个原生服务停止。核对 社区 API 部署结果、原库身份、导出清单和已提交结果，匹配后只补缺失步骤。发现冲突时查私有日志和备份。 |
| `converted` | 已完成数据转换，只继续新版部署和验收。 |
| `completed` | 后续部署直接跳过专项备份与转换，常规服务恢复逻辑生效。 |

中断优先重跑原联合 Action。若 社区 API 发布目录不完整，先检查该提交的私有失败日志和回退记录。禁止用旧版服务直接读取转换后的规则。备份目录检查不能替代恢复演练，回退前先核对切换后的增量。

## 自动化执行接线

Mosquitto 的 `ingress_v1` 持久化事件只投递 Encore。HTTP 调用在数据库事务外进行，effect ID 用于重复投递去重。

服务凭据保存在服务器 `automation-service.private.json`。社区进程必须设置 GOTP_AUTOMATION_BASE_URL、GOTP_AUTOMATION_TOKEN、GOTP_AUTOMATION_DEPLOYMENT_ID。GOTP_AUTOMATION_MODE 可省略，只接受 native。Encore 使用对应的 `TP_AUTOMATION_SERVICE_TOKEN` 和 `TP_SOURCE_DEPLOYMENT_ID`。这是一套独立服务身份，不使用用户登录 Token。`/internal/automation/` 不经浏览器网关开放。

命令仍由社区现有持久化队列与 MQTT dispatcher 下发，新引擎只提交带租户、幂等键、scope 和 generation 的意图。首次切换与真实设备闭环由验收步骤执行，自动部署保留当前模式。

## 定时与重试唤醒

Action 发布原生服务后安装并验证 `tp-automation-tick.timer`，每 5 秒运行一个不重叠的 oneshot。它从服务器现有 `automation-service.private.json` 读取服务身份，调用回环地址 `/internal/automation/tick`；先恢复已持久化未处理事件，再处理到期规则、等待续跑及 outbox。浏览器 `/v1/tick`、`/v1/recover` 已移除，不能用个人登录身份执行全库扫描。

服务器用 `systemctl status tp-automation-tick.timer tp-automation-tick.service` 检查；最近结果在 `/opt/tp-community-actions/automation-scheduler/last-tick.json`。service 单次失败会在下一轮重新运行，错误不包含凭据；失败不切旧引擎。修改定时规则不需要重新部署。

## 通知身份自动管理

部署程序首次生成安装身份并写入服务器 `notification-service.identity.private.json`（0600）。重复部署复用，升级时只补缺少的验证码身份。部署 ID 不一致时停止。三种身份按用途隔离。

- 自动化向通知核心 `/internal/notification/source-credentials` 申请单租户、单部署的 source 凭据，有效期 15 分钟。数据库只存哈希，调用方只在内存缓存。授权依据是当前平台插件租户授权。
- 通知核心向 社区 API 读取租户、成员和 App 设备，使用独立只读身份。SQL 按租户及成员匹配。
- 社区 API 使用 `NOTIFICATION_VERIFICATION_TOKEN` 调用通知核心 `/internal/notification/verification-email`。仅通知核心的私有环境配置 `NOTIFICATION_VERIFICATION_SMTP_CONFIG`。首次升级优先保留已有值，缺少时读取旧版验证码使用的唯一启用平台邮箱，绝不取租户配置。接续字段为 `host`、`port`、`from_email`、`from_password` 和 `ssl`。先核验 `NOTIFICATION_DEFAULT_SMTP_PLUGIN_ORIGIN` 对应已启用的官方 SMTP 1.0.1 和主机允许列表。多个启用账号或字段无效时停止升级。没有启用账号时保留未配置状态，验证码发送会失败。完成后只读取新配置。禁止记录请求正文、邮箱和凭据。

凭据固定对应授权版本与插件状态版本；撤销授权后旧凭据失效，重新授权不会恢复旧凭据。机器身份轮换也会使旧租期失效。服务重启或停机超过租期后自动重新获取；遇到 401 刷新一次，使用原事件和幂等键重试，不能重复产生业务通知。

首次升级通过通知库 0004 迁移撤销旧 source/projection 凭据。自动部署删除旧租户 Token 映射、旧静态发送 Token、手填租户名单、手动签发工具及通知续期 timer；现有插件授权、策略、设备绑定、发送记录和服务商配置保留。后台进程通过完整环境重建，避免 PM2 update-env 遗留已删除变量。

安装级身份端点仅用于内部服务通信。跨主机必须 HTTPS，本部署同机进程使用字面回环 IP。应用层拒绝重定向，不向其他目标转发凭据。公网 Nginx 对 `/internal/notification/`、`/api/v2/notification-ingress/`、`/api/v1/notification/source-` 三个前缀直接返回 404。部署前确认自动化直连通知核心，私有成员目录访问正常。

UniPush、微信、短信等服务商密钥仍通过已有渠道配置管理。添加租户时只需要平台授权插件、租户配置渠道和启用通知策略，不需要运维修改任何凭据文件。

验收需包含：多租户隔离、授权撤销及重新授权、服务重启、凭据到期自动刷新，以及 MQTT 上报触发告警后手机实际接收。通知核心受理成功不等同于手机已送达。

### Community notification add-ons

Before stopping native services, the deploy, retry and recovery workflows reconcile
the separate `tp-c-addons` Compose project from `notification_addons.json`.
The existing host supplies `notify-kit/combined.pem` with legacy trust and the
SMS/DingTalk installers. Keep the IPC directory, private identities and named
volumes across releases. The host-network Core uses the fixed bridge addresses in
the template. Reserve 172.29.253.0/28 for this project. No new public ports are needed.
Only the manager has access to Docker. Recheck the installer publisher keys, runtime
image and Alpine index when advancing the notification runtime beyond v1.4.8.
