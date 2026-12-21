# 阿里云物联网平台北向插件 1.0.0

`io.thingspanel.sink.aliyun-iot` 使用相邻 northbound-sdk-go。设置 NB_PLUGIN_TOKEN 后运行 `go run . --host 127.0.0.1 --port 18084`。平台访问令牌也可通过 --token 指定。

配置示例

```json
{"endpoint":"a1234567890.iot-as-mqtt.cn-shanghai.aliyuncs.com","productKey":"a1234567890","deviceName":"dev01"}
```

在 secrets 中单独提供 deviceSecret。endpoint 填控制台 MQTT 域名，支持上述产品域名及 iot-xxx.mqtt.iot.aliyuncs.com。固定 TLS 1883，系统信任链校验，securemode=2，HMAC-SHA256。仅适用于支持该端口及证书链的实例。validate 仅检查格式，open 建立会话。

一个连接对应一个独占云设备。请勿让其他进程或真实设备同时使用该三元组。进程内相同连接重复打开共享会话，最后一个句柄关闭时断开。请先关闭旧连接再轮换凭据。每次写一条 telemetry 或 attribute，data 为非空属性对象，例如 {"temp":2}，原样作为 Alink params。请提前按云端物模型对齐标识符、类型和单位。不同来源写入同一连接会汇入同一设备。

QoS 1 PUBACK 仅证明代理确认，物模型处理结果须另查云端。发送后未确认返回 unknown，重发可能重复。断线后重新 open。离线测试使用 `go test ./...`，不访问云端。

[官方连接示例](https://help.aliyun.com/en/iot/getting-started/using-mqtt-fx-to-access-iot-platform) · [属性上报示例](https://help.aliyun.com/en/iot-studio/getting-started/upload-temperature-and-humidity-data)
