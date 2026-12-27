package controlstore

import (
	"errors"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"os"
	"project/internal/controlbinding"
	"sync"
	"testing"
)

func TestControlStoreIsolated(t *testing.T) {
	dsn := os.Getenv("TP_CONTROL_TEST_DSN")
	if dsn == "" {
		t.Skip("isolated PostgreSQL not configured")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sql, _ := db.DB()
	defer sql.Close()
	sql.SetMaxOpenConns(1)
	run := func(q string) {
		if err := db.Exec(q).Error; err != nil {
			t.Fatal(err)
		}
	}
	run(`CREATE TEMP TABLE devices(id text primary key,tenant_id text,device_number text,device_config_id text,parent_id text,access_way text,service_access_id text,activate_flag text,is_enabled text,is_online int,protocol_config json,update_at timestamp);
 CREATE TEMP TABLE device_configs(id text,tenant_id text,device_template_id text,device_type text,protocol_type text,native_thing_model_id text);
 CREATE TEMP TABLE device_templates(id text,tenant_id text);
 CREATE TEMP TABLE device_model_telemetry(id text,device_template_id text,tenant_id text,data_identifier text,read_write_flag text,data_type text);
 CREATE TEMP TABLE data_scripts(device_config_id text);
 CREATE TEMP TABLE device_topic_mappings(device_config_id uuid);
 CREATE TEMP TABLE telemetry_set_logs(id text primary key,device_id text,operation_type text,data json,created_at timestamp,user_id text,description text);
 INSERT INTO devices VALUES('d','t','unit-1','c',NULL,'A',NULL,'active','',1,'{"unrelated":"keep"}',now()),('d2','t','unit-2','c',NULL,'A',NULL,'active','enabled',1,'{}',now());
 INSERT INTO device_configs VALUES('c','t','m','1','MQTT',NULL);
 INSERT INTO device_templates VALUES('m','t');
 INSERT INTO device_model_telemetry VALUES('1','m','t','relay','RW','Boolean');`)
	doc, err := Configure(db, "t", "d", nil)
	if err != nil || len(doc.ControlBindings.Items) != 0 {
		t.Fatal(err)
	}
	if _, err := Configure(db, "other", "d", nil); !errors.Is(err, ErrMissing) {
		t.Fatal("tenant isolation", err)
	}
	doc.ControlBindings.Items = []controlbinding.Item{{ID: "power", ReadIdentifier: "relay", TargetIdentifier: "relay", ValueType: "Boolean", Protocol: "mqtt", Operation: "telemetry/control"}}
	bound, err := Configure(db, "t", "d", &doc)
	if err != nil || bound.Revision == doc.Revision {
		t.Fatal(err)
	}
	if _, err = Configure(db, "t", "d", &doc); !errors.Is(err, ErrConflict) {
		t.Fatal("stale write")
	}
	if _, err = Configure(db, "t", "d2", &bound); err == nil {
		t.Fatal("cross-device binding")
	}
	var keep string
	db.Raw("SELECT protocol_config->>'unrelated' FROM devices WHERE id='d'").Scan(&keep)
	if keep != "keep" {
		t.Fatal("changed options")
	}
	value := true
	req := controlbinding.Execution{Revision: bound.Revision, ControlID: "power", Value: &value}
	var wg sync.WaitGroup
	results := make(chan bool, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, err := Reserve(db, "t", "d", "actor", "key", req)
			if err == nil && string(r.Payload) != `{"relay":true}` {
				t.Error("payload")
			}
			results <- err == nil
		}()
	}
	wg.Wait()
	if <-results == <-results {
		t.Fatal("duplicate admission")
	}
	run("UPDATE device_model_telemetry SET read_write_flag='R'")
	if _, err = Reserve(db, "t", "d", "actor", "other", req); err == nil {
		t.Fatal("read only")
	}
	run("UPDATE device_model_telemetry SET read_write_flag='RW'")
	run("UPDATE devices SET is_online=0")
	if _, err = Reserve(db, "t", "d", "actor", "other", req); !errors.Is(err, ErrOffline) {
		t.Fatal(err)
	}
	run("UPDATE devices SET is_online=1")
	bound.ControlBindings.Items = []controlbinding.Item{}
	revoked, err := Configure(db, "t", "d", &bound)
	if err != nil || len(revoked.ControlBindings.Items) != 0 {
		t.Fatal("revoke", err)
	}
	if _, err = Reserve(db, "t", "d", "actor", "other", req); !errors.Is(err, ErrConflict) {
		t.Fatal("old revision accepted")
	}
	for _, q := range []string{"INSERT INTO data_scripts VALUES('c')", "DELETE FROM data_scripts;UPDATE device_configs SET native_thing_model_id='model'", "UPDATE device_configs SET native_thing_model_id=NULL,device_type='2'"} {
		run(q)
		if _, err = Configure(db, "t", "d", nil); !errors.Is(err, ErrMissing) {
			t.Fatal("unsupported device", q, err)
		}
	}
}
