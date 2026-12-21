# 通知策略离线切换

47 主线由[联合部署 Action](../../../deploy/community-test/ENCORE.md#47-首次升级通知)自动执行。该环境不要再手工导入。以下步骤面向其他 PostgreSQL 存量升级。新装直接执行通知库增量迁移。切换前暂停旧入口和规则写入，备份三个库，核清待发送、处理中、未知结果及回执。先在隔离副本完整演练。每次只处理一个已核实的租户和部署。

在 `encore-api` 目录运行。通过现有私有环境提供 `PGHOST`、`PGDATABASE`、`PGUSER`、`PGPASSFILE`、`NOTIFICATION_SOURCE_DEPLOYMENT_ID`。通知库还需要原快照密钥环。每一步独立切换到对应数据库，核对数据库名、主机、schema 和租户。清单存放在受限的临时目录，不提交。

1. **社区库**　用 `psql -X -qAt -v ON_ERROR_STOP=1 -v deployment=<部署ID> -v tenant=<租户ID> -f cmd/notification-cutover/export.sql` 导出一行 JSON。空结果表示存在冲突或在途事件。逐项核对路由数量、策略 ID、默认指向。不可用空清单代替失败结果。
2. **通知库**　按 [迁移说明](../notification-migrate/README.md) 应用到 `0011`。将核实的清单送入下方 `core` 命令的标准输入。它核对租户、历史投影、精确版本、模板用途、渠道和授权，输出带用途的清单。
3. **自动化库**　把上一步输出送入 `rules` 命令。检查启用规则、受影响修订数和待重选的停用规则。`result_hash` 是预期转换后所有未删除规则的内容、启停和版本摘要，写入后复查时应一致，`revisions` 应为零。两个命令默认使用只读事务。
4. **执行**　全部核对通过后，分别用同一份原始清单给 `core` 增加 `-apply`，再将其本次输出给 `rules -apply`。保留两份输出用于核对。各库独立提交，规则步骤失败时保持停服，查明原因后只重跑规则步骤。已有发布历史会拒绝重复导入。
5. **验收**　核对发布版本、默认选择、规则启停、修订、在途任务及历史幂等键，验证触发、恢复和直接通知后再开放入口。切换失败时保持旧数据和队列，按核心设计回退，禁止双发。

```text
go run -tags notification_standalone ./cmd/notification-cutover -stage core -tenant <租户ID> -database <通知库名>
go run -tags notification_standalone ./cmd/notification-cutover -stage rules -tenant <租户ID> -database <自动化库名>
```

仅导入已发布路由。未匹配的停用别名保留待重选，失效的停用直接动作清空目标，原修订保留。启用规则缺少有效目标、用途或固定版本不符，以及无法判断的默认指向会中止切换。

## 发布前验收

在包含本工具的后端提交上，手动运行 [Notification browser acceptance](../../../.github/workflows/notification-browser-qa.yml)。`installer_commit` 填写已固定配套前端、后端和 Encore 镜像的安装器完整提交号。工作流使用临时环境和模拟渠道，分别跑全新安装和从 v1.4.8 升级。

升级场景先用旧镜像生成一条启用的指定策略告警，再停止测试应用、应用迁移、执行只读预检和正式转换。确认只新增一个规则修订、再次预检无变化，随后启动新版本验证原规则触发和恢复。新建策略直接使用 v2 发布接口。此流程只处理模拟租户，不能替代目标环境的逐租户核对和实发验收。
