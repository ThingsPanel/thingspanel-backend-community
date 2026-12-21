# 中国电信 CTWing AEP 北向插件

`io.thingspanel.sink.ctwing` 1.0.0 使用相邻的 northbound-sdk-go，提供 northbound-connector/v1 接口。用 Go 1.23+ 执行 `go run . --host 127.0.0.1 --port 18085`。平台内部令牌由环境变量 NB_PLUGIN_TOKEN 或 --token 提供。

在 AEP 创建 MQTT 非透传产品，配置数据上报服务，登记设备并保存特征串。在 ThingsPanel 配置：

- config 为 `{"deviceId":"替换为AEP设备ID","topic":"topic/data"}`，请把示例主题换成产品服务中实际的数据上报 Topic。
- secrets 为 `{"password":"替换为设备特征串"}`。设备 ID 同时用作 ClientID 和非空用户名。固定连接 mqtt.ctwing.cn:8883，使用系统根证书验证 TLS。
- 每条连接只对应一个云设备。请按源设备过滤数据，避免不同设备的数据写入同一云设备。telemetry 和 attribute 的 data 应为非空对象，如 `{"temp":12}`。字段名称和类型须符合产品模型。单次一条，最多 65536 字节。

Validate 检查配置，Open 登录，空闲五分钟后释放。进程内相同配置复用会话，按设备串行发布。切换连接前需关闭旧实例，请勿让其他进程或硬件同时使用同一 ClientID。QoS 1 的 PUBACK 仅证明代理收到消息。未确认时返回 unknown，重发可能重复。上线前请用测试设备核对 AEP 设备在线状态和最新属性值。

离线测试运行 `go test -race ./...`。协议参考[移远 CTWing AEP 对接指南](https://forumschinese.quectel.com/uploads/short-url/kbpj3weZTxk5v2GJup4wUDWZnbV.pdf#page=23)。未使用真实云设备验收。
