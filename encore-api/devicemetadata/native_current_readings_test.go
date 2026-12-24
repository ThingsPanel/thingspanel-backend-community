package devicemetadata

import (
	"context"
	"encore.app/internal/tenantidentity"
	"encore.dev/beta/errs"
	"github.com/jackc/pgx/v5"
	"os"
	"testing"
)

func TestCurrentReadingsPostgres(t *testing.T) {
	t.Setenv("TP_CURRENT_READING_TEMPLATE_METADATA", "on")
	dsn := os.Getenv("TP_READINGS_TEST_DSN")
	if dsn == "" {
		t.Skip("set TP_READINGS_TEST_DSN to an empty isolated PostgreSQL database")
	}
	ctx := context.Background()
	c, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(ctx)
	tx, err := c.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx, `
 CREATE TABLE public.devices(id varchar(36) PRIMARY KEY,tenant_id varchar(36));
 CREATE TABLE public.device_configs(id text,tenant_id text,device_template_id text,native_thing_model_id text,native_thing_model_snapshot_id text,native_thing_model_revision int);
 CREATE TABLE public.device_templates(id text,tenant_id text);
 CREATE TABLE public.device_model_telemetry(device_template_id text,data_identifier text,data_name text,unit text,tenant_id text NOT NULL);
 CREATE TABLE public.device_model_attributes(LIKE public.device_model_telemetry);
 INSERT INTO public.device_configs VALUES ('cfg','63a4b529','tpl',NULL,NULL,NULL);
 INSERT INTO public.device_templates VALUES ('tpl','63a4b529');
 INSERT INTO public.device_model_telemetry VALUES ('tpl','a','温度','°C','63a4b529');
 INSERT INTO public.device_model_attributes VALUES ('tpl','flag','开关',NULL,'63a4b529');
 CREATE TABLE public.telemetry_current_datas(device_id varchar(36),key varchar(255),ts timestamptz(6),number_v float8,bool_v bool,string_v text,tenant_id varchar(36));
 CREATE TABLE public.attribute_datas(LIKE public.telemetry_current_datas,id text DEFAULT 'attr');
 INSERT INTO public.devices VALUES ('d','63a4b529'); ALTER TABLE public.devices ADD device_config_id text DEFAULT 'cfg';
 INSERT INTO public.telemetry_current_datas VALUES
 ('d','a','2026-01-01T00:00:00.123456Z',0,NULL,NULL,'63a4b529'),
 ('d','b',now(),NULL,false,NULL,'63a4b529'),
 ('d','c',now(),NULL,NULL,'42','63a4b529'),
 ('d','other',now(),42,NULL,NULL,'d616bcbb'),
 ('d','unknown',now(),42,NULL,NULL,NULL);
 INSERT INTO public.attribute_datas VALUES ('d','flag',now(),NULL,true,NULL,'63a4b529');
 `)
	if err != nil {
		t.Fatal(err)
	}
	tenant := "63a4b529"
	for _, kind := range []string{"telemetry", "latest-telemetry"} {
		if rows, err := readCurrentSnapshot(ctx, tx, tenant, "missing", kind, true); err != nil || len(rows) != 0 {
			t.Fatalf("%s missing: %v %v", kind, rows, err)
		}
		if _, err := readCurrentSnapshot(ctx, tx, tenant, "missing", kind, false); errs.Code(err) != errs.NotFound {
			t.Fatalf("%s registered: %v", kind, err)
		}
		if _, err := readCurrentSnapshot(ctx, tx, "d616bcbb", "d", kind, true); errs.Code(err) != errs.NotFound {
			t.Fatalf("%s foreign: %v", kind, err)
		}
	}
	rows, err := readCurrentSnapshot(ctx, tx, tenant, "d", "telemetry", true)
	if err != nil || len(rows) != 3 || rows[0].Label != "温度" || rows[0].Unit != "°C" || rows[0].Ts.Nanosecond() != 123456000 || string(rows[0].Value) != "0" || string(rows[1].Value) != "false" || string(rows[2].Value) != `"42"` {
		t.Fatalf("%v %v", rows, err)
	}
	rows, err = readCurrentSnapshot(ctx, tx, tenant, "d", "attribute", false)
	if err != nil || len(rows) != 1 || rows[0].Label != "开关" || rows[0].Unit != "" || rows[0].AttributeID == nil || *rows[0].AttributeID != "attr" || string(rows[0].Value) != "true" {
		t.Fatalf("%v %v", rows, err)
	}
	// Template foreign keys do not enforce the tenant on each field.
	if _, err := tx.Exec(ctx, "UPDATE public.device_model_telemetry SET tenant_id='other'; UPDATE public.device_model_attributes SET tenant_id='other'"); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"telemetry", "attribute"} {
		values, err := readCurrentSnapshot(ctx, tx, tenant, "d", kind, false)
		if err != nil || len(values) == 0 {
			t.Fatalf("%s: %v", kind, err)
		}
		if values[0].Label != "" || values[0].Unit != "" {
			t.Errorf("%s: foreign field metadata returned", kind)
		}
	}
	if _, err := tx.Exec(ctx, "UPDATE public.device_model_telemetry SET tenant_id='63a4b529'; UPDATE public.device_model_attributes SET tenant_id='63a4b529'"); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"UPDATE public.device_configs SET native_thing_model_revision=1", "UPDATE public.device_configs SET native_thing_model_revision=NULL; UPDATE public.device_templates SET tenant_id='other'"} {
		if _, err := tx.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
		rows, err := readCurrentSnapshot(ctx, tx, tenant, "d", "telemetry", false)
		if err != nil || len(rows) != 3 || rows[0].Label != "" || rows[0].Unit != "" {
			t.Fatalf("unexpected template metadata %v %v", rows, err)
		}
	}
	// A UUID spelling of the native owner is not the raw community tenant.
	if _, err := readCurrentSnapshot(ctx, tx, tenantidentity.NormalizePrincipalID(tenant), "d", "telemetry", true); errs.Code(err) != errs.NotFound {
		t.Fatalf("raw tenant alias accepted: %v", err)
	}
	for _, id := range []string{"d", "missing"} {
		_, err = readCurrentSnapshot(ctx, tx, "d616bcbb", id, "telemetry", false)
		if errs.Code(err) != errs.NotFound {
			t.Fatalf("foreign device: %v", err)
		}
	}
}
