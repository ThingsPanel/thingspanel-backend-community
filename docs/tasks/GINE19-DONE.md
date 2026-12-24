# GINE19 未接入设备最新遥测

两个最新遥测入口在元数据鉴权后，仅对未激活且无 runtimeRef 的设备允许缺少运行登记。默认模式返回空页或 data=null。identity 模式照常读取，同一快照确认 ID 不存在才按缺登记处理。保留异租户、数据库失败、已激活及已绑定设备原有语义。

已核对 19/base-api.log 和 default-api.log，补充原生读数、租户隔离及 PostgreSQL 快照测试。格式与差异检查通过。普通 go test 因缺少 Encore 生成的 RecoverInterruptedUploads 入口未执行测试。Encore 构建、数据库回归和真实登录由统筹负责。未操作服务、合并或发布。
