package store

import (
	"context"
	"encoding/json"
	"testing"
)

func TestUserSelectorTenantVisibility(t *testing.T) {
	_, pool := postgresFixture(t)
	s, err := NewLoginStore(pool)
	if err != nil {
		t.Fatal(err)
	}
	_, err = pool.Exec(`CREATE TABLE users(id text primary key,name text,tenant_id text,authority text,status text,email text default 'private');
 INSERT INTO users(id,name,tenant_id,authority,status) VALUES
 ('2','Sam','a','TENANT_USER','N'),('1','Sam','a','TENANT_ADMIN','N'),('3','Tom','a','TENANT_USER','N'),
 ('4','Sam','b','TENANT_USER','N'),('5','Sam','a','TENANT_USER','F'),('6','Sam','a','SYS_ADMIN','N');`)
	if err != nil {
		t.Fatal(err)
	}
	for page, want := range []string{
		`{"total":2,"list":[{"user_id":"1","name":"Sam"}]}`,
		`{"total":2,"list":[{"user_id":"2","name":"Sam"}]}`,
		`{"total":2,"list":[]}`,
	} {
		data, err := s.UserSelector(context.Background(), "a", "am", page+1, 1)
		if err != nil {
			t.Fatal(err)
		}
		got, err := json.Marshal(data)
		if err != nil || string(got) != want {
			t.Errorf("unexpected selector output %s, %v", got, err)
		}
	}
	if _, err := s.UserSelector(context.Background(), "", "", 1, 10); err == nil {
		t.Fatal("accepted empty tenant")
	}
}
