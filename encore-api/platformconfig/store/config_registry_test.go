package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

func TestConfigRegistry(t *testing.T) {
	_, pool := postgresFixture(t)
	s, err := NewLoginStore(pool)
	if err != nil {
		t.Fatal(err)
	}
	_, err = pool.Exec(`CREATE TABLE device_templates(id text primary key,tenant_id text);
 INSERT INTO device_templates VALUES ('model','a');
 CREATE TABLE device_configs(id text primary key,tenant_id text,name text,device_template_id text,protocol_type text,device_type text,voucher_type text,device_conn_type text,protocol_config json,additional_info json,description text,remark text,created_at timestamptz,updated_at timestamptz,template_secret text,auto_register smallint not null default 0,native_binding_revision integer not null default 0,native_thing_model_id text,native_thing_model_snapshot_id text,native_thing_model_revision bigint);`)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	model := "model"
	in := ConfigRegistration{Name: "one", DeviceTemplateID: &model, DeviceType: "2", ProtocolType: "MQTT"}
	protocol := "{}"
	if _, err = s.RegisterConfig(ctx, "b", in, &protocol, nil); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	out, err := s.RegisterConfig(ctx, "a", in, &protocol, nil)
	if err != nil {
		t.Fatal(err)
	}
	if out.Name != "one" || out.ID == "" || out.ID == model {
		t.Fatal(out)
	}
	var disabled bool
	if err = pool.QueryRowContext(ctx, `SELECT template_secret IS NULL AND auto_register = 0 FROM device_configs WHERE id = $1`, out.ID).Scan(&disabled); err != nil || !disabled {
		t.Fatalf("community registration must leave legacy credentials disabled: %v", err)
	}
	if _, err = s.RegisteredConfig(ctx, "b", out.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	page, err := s.RegisteredConfigs(ctx, "a", ConfigFilter{Page: 1, Size: 2, Template: model})
	if err != nil || page.Total != 1 || len(page.Items) != 1 || page.Items[0].ID != out.ID {
		t.Fatal(page, err)
	}

	_, err = pool.Exec(`CREATE TABLE devices(device_config_id text); CREATE TABLE products(device_config_id text); CREATE TABLE data_scripts(device_config_id text); CREATE TABLE market_native_model_imports(local_device_config_id text);`)
	if err != nil {
		t.Fatal(err)
	}
	name := "changed"
	updated, err := s.ChangeConfig(ctx, "a", out.ID, out.Version(), &ConfigLabels{Name: &name})
	if err != nil || updated.Name != name {
		t.Fatal(updated, err)
	}
	if _, err = s.ChangeConfig(ctx, "a", out.ID, out.Version(), nil); !errors.Is(err, ErrConfigChanged) {
		t.Fatal(err)
	}
	if _, err = s.ChangeConfig(ctx, "b", out.ID, updated.Version(), nil); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	for _, table := range []string{"devices", "products", "data_scripts", "market_native_model_imports"} {
		if _, err = pool.Exec("INSERT INTO "+table+" VALUES ($1)", out.ID); err != nil {
			t.Fatal(err)
		}
		if _, err = s.ChangeConfig(ctx, "a", out.ID, updated.Version(), nil); !errors.Is(err, ErrConfigReferenced) {
			t.Fatal(table, err)
		}
		if _, err = pool.Exec("DELETE FROM " + table); err != nil {
			t.Fatal(err)
		}
	}
	revision := int64(0)
	binding := &ConfigurationBinding{ExpectedRevision: &revision, ModelID: "published", SnapshotID: "snapshot", PublishedRevision: 2}
	updated, err = s.ChangeConfig(ctx, "a", out.ID, updated.Version(), &ConfigLabels{ModelBinding: binding})
	if err != nil {
		t.Fatal(err)
	}
	read, err := s.DeviceConfigModel(ctx, "a", out.ID)
	if err != nil || read.DeviceTemplateID != nil || read.NativeBindingRevision != 1 || read.NativeThingModelSnapshotID == nil || *read.NativeThingModelSnapshotID != "snapshot" {
		t.Fatal(read, err)
	}
	clear := &ConfigurationBinding{ExpectedRevision: &revision, Clear: true}
	staleName := "must not change"
	if _, err = s.ChangeConfig(ctx, "a", out.ID, updated.Version(), &ConfigLabels{Name: &staleName, ModelBinding: clear}); !errors.Is(err, ErrConfigChanged) {
		t.Fatal(err)
	}
	revision = 1
	updated, err = s.ChangeConfig(ctx, "a", out.ID, updated.Version(), &ConfigLabels{ModelBinding: clear})
	if err != nil || updated.Name != name {
		t.Fatal(updated, err)
	}
	read, err = s.DeviceConfigModel(ctx, "a", out.ID)
	if err != nil || read.NativeBindingRevision != 2 || read.NativeThingModelID != nil || read.NativeThingModelSnapshotID != nil || read.NativeThingModelRevision != nil {
		t.Fatal(read, err)
	}
	if _, err = s.ChangeConfig(ctx, "a", out.ID, updated.Version(), nil); err != nil {
		t.Fatal(err)
	}
	if _, err = s.RegisteredConfig(ctx, "a", out.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
}
