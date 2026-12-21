package main

import (
	"bytes"
	"encoding/json"
	mqtt "github.com/eclipse/paho.mqtt.golang"
	nb "github.com/thingspanel/northbound-sdk-go"
	"net/http/httptest"
	"testing"
)

func TestSDKRoundTrip(t *testing.T) {
	s := &sink{newClient: func(*mqtt.ClientOptions) mqtt.Client { return &fake{ack: true} }}
	h := nb.NewServer(s, nb.ServerOptions{Token: "internal"})
	call := func(path string, body any, out any) {
		b, _ := json.Marshal(body)
		method := "POST"
		if body == nil {
			method = "GET"
		}
		req := httptest.NewRequest(method, "/v1/"+path, bytes.NewReader(b))
		req.Header.Set("Authorization", "Bearer internal")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != 200 || bytes.Contains(w.Body.Bytes(), []byte("private-value")) || json.Unmarshal(w.Body.Bytes(), out) != nil {
			t.Fatal(path, w.Code)
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/v1/describe", nil))
	if w.Code < 400 {
		t.Fatal("no auth")
	}
	var desc nb.Descriptor
	call("describe", nil, &desc)
	if desc.ID != "io.thingspanel.sink.aliyun-iot" || desc.ContractVersion != nb.ContractVersion || desc.Capabilities.MaxBatchEvents != 1 || desc.SecretFields[0] != "deviceSecret" {
		t.Fatal(desc)
	}
	o := nb.OpenRequest{ConnectionID: "c", ContractVersion: nb.ContractVersion, Config: json.RawMessage(`{"endpoint":"abc.iot-as-mqtt.cn-shanghai.aliyuncs.com","productKey":"abc","deviceName":"dev"}`)}
	var a nb.OpenResponse
	call("open", o, &a)
	if a.OK {
		t.Fatal("missing secret accepted")
	}
	o.Secrets = map[string]string{"deviceSecret": "private-value"}
	var valid nb.ValidationResult
	call("validate", nb.ValidateRequest{Config: o.Config, Secrets: o.Secrets, ContractVersion: nb.ContractVersion}, &valid)
	if !valid.OK {
		t.Fatal(valid)
	}
	call("open", o, &a)
	if !a.OK || a.InstanceID == "" {
		t.Fatal(a)
	}
	wr := nb.WriteRequest{ContractVersion: nb.ContractVersion, ConnectionID: "c", InstanceID: a.InstanceID, Items: []nb.WriteItem{{DeliveryID: "d", EventType: "telemetry", Data: json.RawMessage(`{"temp":12}`)}}}
	var out nb.WriteResponse
	call("write", wr, &out)
	if len(out.Results) != 1 || out.Results[0].Status != nb.StatusDelivered || out.Results[0].DeliveryID != "d" {
		t.Fatal(out)
	}
	var v map[string]bool
	call("close", nb.CloseRequest{ContractVersion: nb.ContractVersion, ConnectionID: "c", InstanceID: a.InstanceID}, &v)
	call("write", wr, &out)
	if !v["ok"] || out.Results[0].Status == nb.StatusDelivered {
		t.Fatal("stale handle")
	}
}
