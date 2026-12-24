package store

import (
	"context"
	"errors"
	"testing"

	"encore.app/platformconfig/app"
)

func TestDictionaryKeyRevocation(t *testing.T) {
	_, db := postgresFixture(t)
	s, err := NewLoginStore(db)
	if err != nil {
		t.Fatal(err)
	}
	exec := func(q string) {
		t.Helper()
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE TABLE users(id text PRIMARY KEY,tenant_id text,status text,authority text);
 CREATE TABLE open_api_keys(api_key text UNIQUE,created_id text,tenant_id text,status smallint);
 INSERT INTO users VALUES('owner','a','N','SYS_ADMIN');
 INSERT INTO open_api_keys VALUES('active','owner','a',1),('disabled','owner','a',0),('other','owner','b',1),('missing','absent','a',1),('orphan',NULL,'a',1)`)
	ctx := context.Background()
	p, e := s.KeyPrincipal(ctx, "active")
	if e != nil || p.SubjectID != "owner" || p.TenantID != "a" || len(p.Roles) != 0 {
		t.Fatalf("unexpected key identity: %+v %v", p, e)
	}
	deny := func(k string) {
		t.Helper()
		if _, err := s.KeyPrincipal(ctx, k); !errors.Is(err, app.ErrUnauthorized) {
			t.Fatal("expected authentication rejection", err)
		}
	}
	for _, k := range []string{"", "disabled", "other", "missing", "orphan", "unknown", "active,other"} {
		deny(k)
	}
	exec("UPDATE users SET status='F'")
	deny("active")
	exec("UPDATE users SET status='N'; UPDATE open_api_keys SET status=0 WHERE api_key='active'")
	deny("active")
	exec("DELETE FROM open_api_keys")
	deny("active")
}

func TestLoginSettingsReadProjection(t *testing.T) {
	_, db := postgresFixture(t)
	s, err := NewLoginStore(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`CREATE TABLE logo(id text,system_name text,logo_cache text,logo_background text,logo_loading text,home_background text,remark text);
 INSERT INTO logo VALUES('a','site','cache','background','loading','home',NULL);
 CREATE TABLE sys_function(id text,name text,enable_flag text,description text,remark text);
 INSERT INTO sys_function VALUES('1','captcha','disable','验证码登陆',NULL),('2','signup','enable',NULL,'note')`); err != nil {
		t.Fatal(err)
	}
	logos, err := s.Logos(context.Background())
	if err != nil || len(logos) != 1 || logos[0] != (Logo{ID: "a", SystemName: "site", Cache: "cache", Background: "background", Loading: "loading", Home: "home"}) {
		t.Fatalf("logo: %+v %v", logos, err)
	}
	values, err := s.Functions(context.Background())
	if err != nil || len(values) != 2 || values[0].ID != "2" || values[0].Description != nil || values[0].Flag != "enable" || values[1].Name != "captcha" {
		t.Fatalf("functions: %+v %v", values, err)
	}
}
