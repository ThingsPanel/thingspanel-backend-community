package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"gorm.io/gorm"
)

func TestConfigRegistryAssign(t *testing.T) {
	_, pool := postgresFixture(t)
	s, err := NewLoginStore(pool)
	if err != nil {
		t.Fatal(err)
	}
	_, err = pool.Exec(`CREATE TABLE device_configs(id text primary key,tenant_id text,name text,device_type text);
 CREATE TABLE devices(id text primary key,tenant_id text,name text,parent_id text,device_config_id text,activate_flag text,created_at timestamptz);
 CREATE TABLE r_group_device(tenant_id text,group_id text,device_id text);
 INSERT INTO device_configs VALUES ('gw','a','gateway','2'),('direct','a','direct','1'),('other','b','other','1');
 INSERT INTO devices VALUES ('a','a','A',null,null,'active',now()),('b','a','B','a',null,'active',now()),('c','a','C',null,null,'active',now()),('d','b','D',null,null,'active',now());
 INSERT INTO r_group_device VALUES ('a','g','b'),('b','g','c');`)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, tc := range []struct {
		cfg, id string
		want    error
	}{{"direct", "a", ErrConfigRole}, {"direct", "b", ErrConfigRole}, {"gw", "d", sql.ErrNoRows}, {"other", "a", sql.ErrNoRows}} {
		if e := s.AssignConfig(ctx, "a", tc.cfg, []string{"c", tc.id}); !errors.Is(e, tc.want) {
			t.Fatal(tc, e)
		}
	}
	rows, err := s.ConfigurableDevices(ctx, "a", "g", "", "unbound", 1, 20)
	if err != nil || len(rows) != 1 || rows[0].ID != "b" {
		t.Fatal(rows, err)
	}
	if err = s.AssignConfig(ctx, "a", "gw", []string{"b", "a"}); err != nil {
		t.Fatal(err)
	}
	if err = s.AssignConfig(ctx, "a", "gw", []string{"a", "c"}); !errors.Is(err, ErrConfigChanged) {
		t.Fatal(err)
	}
	rows, err = s.ConfigurableDevices(ctx, "a", "", "", "unbound", 1, 20)
	if err != nil || len(rows) != 1 || rows[0].ID != "c" {
		t.Fatal(rows, err)
	}
	ch := make(chan error, 2)
	for _, id := range []string{"gw", "direct"} {
		go func(cfg string) { ch <- s.AssignConfig(ctx, "a", cfg, []string{"c"}) }(id)
	}
	a, b := <-ch, <-ch
	if !(a == nil && errors.Is(b, ErrConfigChanged) || b == nil && errors.Is(a, ErrConfigChanged)) {
		t.Fatal(a, b)
	}
}

func TestConfigRegistryEmptyBinding(t *testing.T) {
	_, pool := postgresFixture(t)
	s, err := NewLoginStore(pool)
	if err != nil {
		t.Fatal(err)
	}
	_, err = pool.Exec(`CREATE TABLE device_configs(id varchar(36) primary key,tenant_id text,name text,device_type text);
 CREATE TABLE devices(id text primary key,tenant_id text,name text,parent_id text,device_config_id varchar(36),activate_flag text,created_at timestamptz);
 CREATE TABLE r_group_device(tenant_id text,group_id text,device_id text);
 INSERT INTO device_configs VALUES ('direct','a','direct','1'),('other','b','other','1');
 INSERT INTO devices VALUES ('e','a','A',null,'','active',now()),('x','a','A',null,'other','active',now()),('y','a','A',null,'missing','active',now()),('z','a','A',null,'','inactive',now()),('f','b','A',null,'','active',now());
 INSERT INTO r_group_device SELECT tenant_id,'g',id FROM devices;`)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, group := range []string{"", "g"} {
		for _, scope := range []string{"", "unbound", "bound"} {
			rows, err := s.ConfigurableDevices(ctx, "a", group, "A", scope, 1, 20)
			if err != nil {
				t.Fatal(err)
			}
			if scope == "bound" {
				if len(rows) != 0 {
					t.Fatal(rows)
				}
			} else if len(rows) != 1 || rows[0].ID != "e" || rows[0].DeviceConfigID != nil || rows[0].ConfigName != nil {
				t.Fatal(rows)
			}
		}
	}
	if err = s.AssignConfig(ctx, "a", "direct", []string{"e"}); err != nil {
		t.Fatal(err)
	}
	rows, err := s.ConfigurableDevices(ctx, "a", "g", "A", "bound", 1, 20)
	if err != nil || len(rows) != 1 || rows[0].ID != "e" || rows[0].DeviceConfigID == nil || *rows[0].DeviceConfigID != "direct" {
		t.Fatal(rows, err)
	}
}

type assignmentAckPool struct{ gorm.ConnPool }
type assignmentAckTx struct{ *sql.Tx }

func (p assignmentAckPool) BeginTx(ctx context.Context, opts *sql.TxOptions) (gorm.ConnPool, error) {
	tx, err := p.ConnPool.(gorm.TxBeginner).BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	return &assignmentAckTx{tx}, nil
}
func (t assignmentAckTx) Commit() error {
	if err := t.Tx.Commit(); err != nil {
		return err
	}
	return errors.New("lost commit acknowledgement")
}
func (t assignmentAckTx) Rollback() error {
	if err := t.Tx.Rollback(); err != nil {
		return err
	}
	return errors.New("lost rollback acknowledgement")
}

func TestConfigRegistryAssignmentUnknown(t *testing.T) {
	_, pool := postgresFixture(t)
	s, err := NewLoginStore(pool)
	if err != nil {
		t.Fatal(err)
	}
	_, err = pool.Exec(`CREATE TABLE device_configs(id text primary key,tenant_id text,device_type text);
 CREATE TABLE devices(id text primary key,tenant_id text,parent_id text,device_config_id text);
 INSERT INTO device_configs VALUES ('gw','a','2');
 INSERT INTO devices VALUES ('one','a',null,null),('two','a',null,null);`)
	if err != nil {
		t.Fatal(err)
	}
	s.db.Statement.ConnPool = assignmentAckPool{pool}
	ctx := context.Background()
	if err = s.AssignConfig(ctx, "a", "gw", []string{"one"}); !errors.Is(err, ErrAssignmentUnknown) {
		t.Fatal(err)
	}
	if err = s.AssignConfig(ctx, "a", "gw", []string{"one", "two"}); !errors.Is(err, ErrAssignmentUnknown) || !errors.Is(err, ErrConfigChanged) {
		t.Fatal(err)
	}
	var ok bool
	if err = pool.QueryRow(`SELECT (SELECT device_config_id FROM devices WHERE id='one')='gw' AND (SELECT device_config_id FROM devices WHERE id='two') IS NULL`).Scan(&ok); err != nil || !ok {
		t.Fatal(err, ok)
	}
}
