# GINE16 设备详情运行状态

沿用 Encore 的租户与设备可见性检查、运行身份解析和 Broker Owner 连接证据。未注册设备返回 200、connectivity=unknown、reason=runtime_unregistered。identity 模式仍按设备 ID 查询，只有无绑定、未激活且 Owner 明确返回空 404 时才按未注册处理。已绑定设备的 404、过期响应、异常载荷和依赖故障保留失败语义。未配置或无效的状态服务返回 503、code=runtime_configuration_unavailable。显式 legacy 模式保持不支持连接状态的原语义。

需要 TP_MQTT_INPUT_PROFILE=ingress_v1、TP_BROKER_OWNER_URL、TP_BROKER_EVIDENCE_TOKEN 和可用的 Broker Owner。未改注册、写入或运行配置。前端两处详情页区分未注册、状态未知与读取失败。

停 Gin 候选环境已验证两租户实登、旧设备、新建未接入设备和跨租户 404。无新鲜证据时不推断在线或离线。未接入设备的独立 readings 请求仍可能返回 503，未纳入本次状态读链。

验收索引见外部 artifacts/GINE/mainline/并行执行/设备三专题/16/进展.md。

使用隔离 MQTT 客户端连接并断开，实登查询同一设备依次得到 200 online 和 200 offline，另一租户查询返回 404。组合回归通过 Encore 状态与诊断一致性测试，包括 identity 下的未注册、缺配置、读取失败、在线、离线、证据过期和缺失。前端生产构建、5 项传输层测试及 31 项相关 Vitest 通过。
