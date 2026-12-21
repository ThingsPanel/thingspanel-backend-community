package main

import (
	"context"
	"encoding/json"
	mqtt "github.com/eclipse/paho.mqtt.golang"
	nb "github.com/thingspanel/northbound-sdk-go"
	"testing"
	"time"
)

type token bool

func (token) Wait() bool                       { return true }
func (t token) WaitTimeout(time.Duration) bool { return bool(t) }
func (token) Done() <-chan struct{}            { return nil }
func (token) Error() error                     { return nil }

type fake struct {
	mqtt.Client
	online, ack bool
	calls       int
	topic       string
	b           []byte
}

func (f *fake) Connect() mqtt.Token    { f.online = true; f.calls++; return token(true) }
func (f *fake) IsConnectionOpen() bool { return f.online }
func (f *fake) Disconnect(uint)        { f.online = false }
func (f *fake) Publish(topic string, q byte, r bool, b interface{}) mqtt.Token {
	if q != 1 || r {
		panic("bad publish")
	}
	f.topic = topic
	f.b = b.([]byte)
	return token(f.ack)
}
func TestDevice(t *testing.T) {
	ctx := context.Background()
	f := &fake{ack: true}
	s := sink{newClient: func(o *mqtt.ClientOptions) mqtt.Client {
		if o.Username != "dev&abc" || len(o.Password) != 64 || o.TLSConfig.InsecureSkipVerify || o.AutoReconnect {
			t.Fatal("auth")
		}
		return f
	}}
	req := nb.OpenRequest{ConnectionID: "conn", Config: json.RawMessage(`{"endpoint":"abc.iot-as-mqtt.cn-shanghai.aliyuncs.com","productKey":"abc","deviceName":"dev"}`), Secrets: map[string]string{"deviceSecret": "example"}}
	for _, raw := range []string{`{"endpoint":"iot-a.mqtt.iot.aliyuncs.com.evil","productKey":"abc","deviceName":"dev"}`, `{"endpoint":"iot-a.mqtt.iot.aliyuncs.com","productKey":"abc","deviceName":"dev","deviceSecret":"x"}`} {
		if _, ok := parse([]byte(raw), req.Secrets); ok {
			t.Fatal(raw)
		}
	}
	a, _ := s.Open(ctx, req)
	b, _ := s.Open(ctx, req)
	s.Close(ctx, a.InstanceID)
	if !a.OK || !b.OK || f.calls != 1 || !f.online {
		t.Fatal("reuse")
	}
	r := nb.WriteRequest{ConnectionID: "conn", InstanceID: b.InstanceID, Items: []nb.WriteItem{{DeliveryID: "id", EventType: "telemetry", Data: json.RawMessage(`{"temp":2}`)}}}
	v, _ := s.Write(ctx, r)
	var msg struct {
		Method string
		Params map[string]int
	}
	if v[0].Status != nb.StatusDelivered || f.topic != "/sys/abc/dev/thing/event/property/post" || json.Unmarshal(f.b, &msg) != nil || msg.Method != "thing.event.property.post" || msg.Params["temp"] != 2 {
		t.Fatal(v)
	}
	f.ack = false
	r.Items[0].EventType = "attribute"
	v, _ = s.Write(ctx, r)
	if v[0].Status != nb.StatusUnknown || *v[0].SafeToRetry || f.online {
		t.Fatal(v)
	}
	s.Close(ctx, b.InstanceID)
}
