package store

import (
	"context"
	"encoding/json"
	"testing"
)

func TestServicePluginByIdentifier(t *testing.T) {
	_, pool := postgresFixture(t)
	s, err := NewLoginStore(pool)
	if err != nil {
		t.Fatal(err)
	}
	_, err = pool.Exec(`CREATE TABLE service_plugins(id text primary key,name text,service_identifier varchar(100),service_type int,service_config jsonb,remark text);
 INSERT INTO service_plugins VALUES ('z','Duplicate','alpha',2,NULL,NULL),('a','Alpha','alpha',2,'{"password":"private"}','private'),('m','Override','MQTT',2,NULL,NULL);`)
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{
		"MQTT":    `{"id":"","name":"MQTT","service_identifier":"MQTT","service_type":1}`,
		"alpha":   `{"id":"a","name":"Alpha","service_identifier":"alpha","service_type":2}`,
		"missing": "null",
	} {
		info, err := s.ServicePluginByIdentifier(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		got, err := json.Marshal(info)
		if err != nil || string(got) != want {
			t.Errorf("%s: unexpected public fields %s, %v", id, got, err)
		}
	}
}
