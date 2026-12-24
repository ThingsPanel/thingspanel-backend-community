package store

import (
	"context"
	"encoding/json"
	"testing"
)

func TestDeviceConfigMenuIsolation(t *testing.T) {
	_, pool := postgresFixture(t)
	s, err := NewLoginStore(pool)
	if err != nil {
		t.Fatal(err)
	}
	_, err = pool.Exec(`CREATE TABLE device_configs(id text primary key,name text,tenant_id text,device_type text,protocol_type text,created_at int,protocol_config text default 'private');
	INSERT INTO device_configs(id,name,tenant_id,device_type,protocol_type,created_at) VALUES
	('a','Meter1','own','1','M',1),('b','Meter2','own','1','M',2),('c','Other','own','1','M',3),
	('d','Meter3','own','2','M',4),('e','Meter4','own','1','X',5),('f','Meter5','other','1','M',6);`)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	options, err := s.DeviceConfigMenu(ctx, "own", "eter", "1", "M")
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(options)
	if err != nil || string(b) != `[{"id":"b","name":"Meter2"},{"id":"a","name":"Meter1"}]` {
		t.Fatalf("options %s: %v", b, err)
	}
	if all, err := s.DeviceConfigMenu(ctx, "own", "", "", ""); err != nil || len(all) != 5 {
		t.Fatalf("unfiltered %v: %v", all, err)
	}
	if _, err := s.DeviceConfigMenu(ctx, "", "", "", ""); err == nil {
		t.Fatal("missing tenant permitted")
	}
}
