# 中国移动 OneNET 属性上报

ThingsPanel 北向插件 io.thingspanel.sink.onenet 1.0.0。使用同级 northbound-sdk-go 实现 northbound-connector/v1。运行前设置环境变量 NB_PLUGIN_TOKEN，或通过 --token 提供平台调用插件的凭据。

```sh
go test -race ./...
go run . --host 127.0.0.1 --port 18083
```

在 OneNET 创建 MQTT 物模型产品和专用设备，定义与输入字段同名、同类型的属性。平台连接配置示例

```json
{"config":{"productId":"Product123","deviceName":"meter01"},"secrets":{"token":"替换为设备访问 token"}}
```

设备 token 由 OneNET 设备密钥生成，到期前更新 secrets 并重新打开连接。产品 ID 和设备名限 1–64 位英文字母、数字、点、下划线或短横线。固定使用 [官方物模型 MQTT TLS 地址](https://open.iot.10086.cn/doc/iot_platform/book/device-connect%26manager/MQTT/mqtt-device-development.html) studio-mqtts.heclouds.com:8883，使用系统信任库校验证书。如需专用 CA，请从官方页面获取并配置系统信任。

Validate 检查配置，Open 登录并订阅回执，空闲五分钟后释放。每个连接对应一个云设备，进程内串行复用。请在平台过滤源设备，多个来源会写入同一云设备。避免其他进程同时登录该设备。

telemetry 和 attribute 的 data 如 `{"temp":23.5}`，转为 [OneJSON](https://open.iot.10086.cn/doc/iot_platform/book/device-connect%26manager/thing-model/protocol/OneJSON/property%26event.html) 的 params.temp.value，有 occurredAt 时附毫秒时间。每次一条，上限 64 KiB。以 QoS 1 发布到 `$sys/{productId}/{deviceName}/thing/property/post`。仅匹配 ID 的 /reply 返回 200 才确认送达。回执不明返回 unknown，不保证幂等，重发前先核实云端记录。测试使用本地替身，尚未实测云端认证与入库。
