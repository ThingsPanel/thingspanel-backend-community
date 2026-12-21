module github.com/thingspanel/northbound-plugin-aliyun-iot

go 1.23

require github.com/eclipse/paho.mqtt.golang v1.4.3

require (
	github.com/gorilla/websocket v1.5.0 // indirect
	github.com/thingspanel/northbound-sdk-go v0.0.0
	golang.org/x/net v0.8.0 // indirect
	golang.org/x/sync v0.1.0 // indirect
)

replace github.com/thingspanel/northbound-sdk-go => ../northbound-sdk-go
