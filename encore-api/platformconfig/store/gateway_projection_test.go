package store

import (
	"context"
	"errors"
	"testing"

	"encore.app/internal/tenantidentity"
)

func TestGatewayProjectionAtomic(t *testing.T) {
	_, pool := postgresFixture(t)
	s, err := NewLoginStore(pool)
	if err != nil {
		t.Fatal(err)
	}
	_, err = pool.Exec(`
 CREATE TABLE users(tenant_id text);
 INSERT INTO users VALUES ('tenant');
 CREATE TABLE device_configs(id text primary key,tenant_id text, device_type text,protocol_type text);
 INSERT INTO device_configs VALUES ('gc','tenant','2','MQTT'),('sc','tenant','3','MQTT');
 CREATE TABLE devices(id text primary key,tenant_id text,device_config_id text,parent_id text,sub_device_addr text);
 INSERT INTO devices VALUES ('g','tenant','gc',null,null),('a','tenant','sc',null,null),('b','tenant','sc',null,null),('x','tenant','sc','g','2');`)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	tenant := tenantidentity.NormalizePrincipalID("tenant")
	moves := []GatewayMove{{Child: "a", Parent: "g", Address: "1"}, {Child: "b", Parent: "g", Address: "2"}}
	run := func(want error) {
		t.Helper()
		if e := s.ApplyGatewayMoves(ctx, tenant, moves); !errors.Is(e, want) {
			t.Fatalf("got %v want %v", e, want)
		}
	}
	run(ErrGatewayProjection)
	var n int
	if err := pool.QueryRow("SELECT count(*) FROM devices WHERE parent_id='g'").Scan(&n); err != nil || n != 1 {
		t.Fatal("partial batch", n, err)
	}
	moves[1].Address = "3"
	if e := s.ApplyGatewayMoves(ctx, tenantidentity.NormalizePrincipalID("foreign"), moves); !errors.Is(e, ErrGatewayProjection) {
		t.Fatal(e)
	}
	run(nil)
	run(nil)
	moves = []GatewayMove{{Child: "a", Previous: "g", OldAddress: "4"}}
	run(ErrGatewayProjection)
	moves[0].OldAddress = "1"
	run(nil)
	run(nil)
	if err := pool.QueryRow("SELECT count(*) FROM devices WHERE id='a' AND parent_id IS NULL AND sub_device_addr IS NULL").Scan(&n); err != nil || n != 1 {
		t.Fatal("unbind", n, err)
	}
	moves = []GatewayMove{{Child: "b", Parent: "a", Address: "1"}}
	run(ErrGatewayProjection)
}

func TestGatewayProjectionNewChildrenRollbackAndRetry(t *testing.T) {
	_, pool := postgresFixture(t)
	s, err := NewLoginStore(pool)
	if err != nil {
		t.Fatal(err)
	}
	_, err = pool.Exec(`
 CREATE TABLE users(tenant_id text);
 INSERT INTO users VALUES ('tenant');
 CREATE TABLE device_configs(id text primary key,tenant_id text,device_type text,protocol_type text,name text,native_binding_revision int,created_at timestamptz not null,updated_at timestamptz not null,other_config jsonb,native_thing_model_id text,native_thing_model_snapshot_id text,native_thing_model_revision bigint);
 INSERT INTO device_configs VALUES ('gc','tenant','2','MQTT','gateway',0,now(),now());
 CREATE TABLE device_id_reservations(id text primary key,tenant_id text,state text,created_at timestamptz not null,deleted_at timestamptz);
 CREATE TABLE devices(id text primary key,tenant_id text,device_config_id text,parent_id text,sub_device_addr text,is_enabled text,activate_flag text,is_online int,name text,device_number varchar(36) unique,voucher varchar(500) not null unique,created_at timestamptz,update_at timestamptz,activate_at timestamptz);
 INSERT INTO devices VALUES ('g','tenant','gc',null,null,'enabled','active',0,'gateway','g','fixture'),('x','tenant',null,'g','2','enabled','inactive',0,'occupied','x','other');`)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	tenant := tenantidentity.NormalizePrincipalID("tenant")
	moves := []GatewayMove{
		{Child: "00000000-0000-4000-8000-000000000001", Parent: "g", Address: "1", Registration: &GatewayChildRegistration{Name: "one", Number: "one", Mode: "activity", Timeout: 180}},
		{Child: "00000000-0000-4000-8000-000000000002", Parent: "g", Address: "2", Registration: &GatewayChildRegistration{Name: "two", Number: "two"}},
	}
	if err = s.ApplyGatewayMoves(ctx, tenant, moves); !errors.Is(err, ErrGatewayProjection) {
		t.Fatal(err)
	}
	var n int
	if err = pool.QueryRow("SELECT (SELECT count(*) FROM devices)+(SELECT count(*) FROM device_configs)+(SELECT count(*) FROM device_id_reservations)").Scan(&n); err != nil || n != 3 {
		t.Fatal("partial registration", err, n)
	}
	moves[1].Address = "3"
	for i := 0; i < 2; i++ {
		if err = s.ApplyGatewayMoves(ctx, tenant, moves); err != nil {
			t.Fatal(err)
		}
	}
	if err = pool.QueryRow(`SELECT count(*) FROM devices WHERE parent_id='g' AND id<>'x' AND activate_flag='active' AND activate_at IS NOT NULL AND is_online=0 AND voucher::jsonb=jsonb_build_object('gatewayChild',id)`).Scan(&n); err != nil || n != 2 {
		t.Fatal("unexpected registration", err, n)
	}

	if err = pool.QueryRow("SELECT count(*) FROM device_id_reservations WHERE state='active' AND tenant_id='tenant'").Scan(&n); err != nil || n != 2 {
		t.Fatal("missing active reservations", err, n)
	}
	if err = pool.QueryRow("SELECT count(*) FROM device_configs WHERE other_config->>'online_timeout'='180'").Scan(&n); err != nil || n != 1 {
		t.Fatal("missing child activity policy", err, n)
	}
	if _, err = pool.Exec("UPDATE device_id_reservations SET state='deleted',deleted_at=now() WHERE id=$1", moves[0].Child); err != nil {
		t.Fatal(err)
	}
	if err = s.ApplyGatewayMoves(ctx, tenant, moves); !errors.Is(err, ErrGatewayProjection) {
		t.Fatal("replayed a deleted identity", err)
	}
}
