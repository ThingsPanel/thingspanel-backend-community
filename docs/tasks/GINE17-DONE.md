# GINE17 设备模板市场读取

手动新建的 add-devices-step1 挂载时和资源中心设备模板市场页共用列表，详情抽屉使用同一市场的详情接口。停 Gin 后，主干 Encore 缺这两条 GET 路由。复用 5ecb3f72 的 platformconfig 目录读取实现，保持前端和业务接口不变。

网关将 /api/v1/device/template/market/list 和 /api/v1/device/template/market/detail/:market_id 交给 Encore。配置 TP_MARKET_CATALOG_URL 为受信的 Horizon HTTPS 根地址。目录读取只向 /api/market/templates 及其详情传递允许的查询参数，不转发平台凭据。缺配置返回 503，目录异常返回 502。

运行 go test ./platformconfig -run TestMarketCatalog 检查参数和响应。可用 TP_MARKET_TEST_URL 指定有数据的 HTTPS 测试目录。

停 Gin 隔离验证中，主干两页均复现 404。候选版两个租户管理员读取本地 HTTPS 固定目录成功，资源中心列表与详情 ID 一致，手动新建可搜索到 Meter。保留不使用模板的默认选项，创建设备返回 201，回读名称一致且页面显示登记结果。匿名列表和详情均为 401，非法分页和非法 ID 均为 400。未连接正式市场，未验收安装、发布或设备凭据签发，测试浏览器限制了凭据写入。
