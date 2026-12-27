package api

import (
	"bytes"
	"encoding/json"
	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"net/http/httptest"
	"os"
	"project/internal/adapter/mqttadapter"
	cb "project/internal/controlbinding"
	"project/internal/downlink"
	"project/internal/service"
	"project/pkg/endpoint"
	"testing"
)

func TestDeviceControlIsolated(t *testing.T) {
	dsn := os.Getenv("TP_CONTROL_TEST_DSN")
	if dsn == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sql, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer sql.Close()
	sql.SetMaxOpenConns(1)
	if err = db.Exec(`CREATE TEMP TABLE users(id text,tenant_id text,authority text,status text);
 INSERT INTO users VALUES('admin','tenant','TENANT_ADMIN','N'),('frozen','tenant','TENANT_ADMIN','F'),('viewer','tenant','TENANT_USER','N'),('other','other','TENANT_ADMIN','N');
 CREATE TEMP TABLE devices(id text,tenant_id text,device_number text,device_config_id text,parent_id text,access_way text,service_access_id text,activate_flag text,is_enabled text,is_online int,protocol_config json,update_at timestamp);
 CREATE TEMP TABLE device_configs(id text,tenant_id text,device_template_id text,device_type text,protocol_type text);
 CREATE TEMP TABLE device_templates(id text,tenant_id text);
 CREATE TEMP TABLE device_model_telemetry(id text,device_template_id text,tenant_id text,data_identifier text,read_write_flag text,data_type text);
 CREATE TEMP TABLE data_scripts(device_config_id text);
 CREATE TEMP TABLE device_topic_mappings(device_config_id uuid);
 CREATE TEMP TABLE telemetry_set_logs(id text primary key,device_id text,operation_type text,data json,created_at timestamp,user_id text,description text);
 INSERT INTO devices VALUES('d','tenant','simulator','c',NULL,'A',NULL,'active','enabled',1,'{}',now());
 INSERT INTO device_configs VALUES('c','tenant','m','1','MQTT');
 INSERT INTO device_templates VALUES('m','tenant');
 INSERT INTO device_model_telemetry VALUES('1','m','tenant','relay','RW','Boolean')`).Error; err != nil {
		t.Fatal(err)
	}
	old := service.GroupApp.TelemetryData
	defer func() { service.GroupApp.TelemetryData = old }()
	bus := downlink.NewBus(1)
	service.GroupApp.TelemetryData.SetDownlinkBus(bus)
	call := func(method, actor, key string, body any, status int) json.RawMessage {
		var raw []byte
		if body != nil {
			raw, _ = json.Marshal(body)
		}
		req := httptest.NewRequest(method, "/", bytes.NewReader(raw))
		req.SetPathValue("deviceID", "d")
		req.Header.Set("X-Control-Actor", actor)
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
		}
		w := httptest.NewRecorder()
		c := endpoint.NewCall(w, req)
		c.Set("automation_owner_tenant", "tenant")
		deviceControlOwner(db)(c)
		if w.Code != status {
			t.Fatalf("%s %s status %d expected %d", method, actor, w.Code, status)
		}
		var data struct {
			Data json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &data); err != nil {
			t.Fatal(err)
		}
		return data.Data
	}
	var doc cb.Document
	if err = json.Unmarshal(call("GET", "admin", "", nil, 200), &doc); err != nil {
		t.Fatal(err)
	}
	doc.ControlBindings.Items = []cb.Item{{ID: "power", ReadIdentifier: "relay", TargetIdentifier: "relay", Protocol: "mqtt", Operation: "telemetry/control", ValueType: "Boolean"}}
	for _, actor := range []string{"frozen", "viewer", "other"} {
		call("PUT", actor, "", doc, 403)
	}
	if err = json.Unmarshal(call("PUT", "admin", "", doc, 200), &doc); err != nil {
		t.Fatal(err)
	}
	key := uuid.NewString()
	value := false
	execution := cb.Execution{Revision: doc.Revision, ControlID: "power", Value: &value}
	call("POST", "admin", "", execution, 400)
	call("POST", "viewer", key, execution, 403)
	call("POST", "admin", key, map[string]any{"controlId": "power", "value": 0, "revision": doc.Revision}, 400)
	receipt := call("POST", "admin", key, execution, 202)
	if !bytes.Contains(receipt, []byte(`"acknowledged":false`)) {
		t.Fatal("missing acceptance distinction")
	}
	call("POST", "admin", key, execution, 409)
	select {
	case msg := <-bus.SubscribeTelemetry():
		if msg.Type != downlink.MessageTypeTelemetry || msg.DeviceType != "1" || msg.Topic != "" || msg.TopicPrefix != "" || msg.DeviceConfigID != "" || mqttadapter.BuildTelemetryControlTopic(msg.DeviceNumber) != "devices/telemetry/control/simulator" || string(msg.Data) != `{"relay":false}` {
			t.Fatal("unexpected downstream routing")
		}
	default:
		t.Fatal("missing simulated control")
	}
	select {
	case <-bus.SubscribeTelemetry():
		t.Fatal("duplicate")
	default:
	}
}
