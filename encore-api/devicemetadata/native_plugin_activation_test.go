package devicemetadata

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	"encore.app/internal/runtimeowner"
	"encore.app/pkg/dbx"
	"encore.dev/beta/errs"
	"project/pkg/pluginruntime"
)

// Supply rows from the metadata owner without starting Encore or a database.
// These tests exercise the decisions made on locked rows, not the SQL itself.
type pluginRow []any

// The standalone Go test runner has no Encore implementation of errs.Code.
func pluginRejected(err error) bool {
	e, ok := err.(*errs.Error)
	return ok && e.Code == errs.FailedPrecondition
}

func (r pluginRow) Err() error {
	if r == nil {
		return sql.ErrNoRows
	}
	return nil
}

func (r pluginRow) Scan(dest ...any) error {
	if err := r.Err(); err != nil {
		return err
	}
	if len(r) != len(dest) {
		return fmt.Errorf("got %d columns, need %d", len(r), len(dest))
	}
	for i, v := range r {
		reflect.ValueOf(dest[i]).Elem().Set(reflect.ValueOf(v))
	}
	return nil
}

type pluginChildRows struct{ ids []string }

func (*pluginChildRows) Close()       {}
func (*pluginChildRows) Err() error   { return nil }
func (r *pluginChildRows) Next() bool { return len(r.ids) > 0 }
func (r *pluginChildRows) Scan(dest ...any) error {
	*dest[0].(*string) = r.ids[0]
	r.ids = r.ids[1:]
	return nil
}

type pluginReadTx struct {
	dbx.Tx // read-only fixture: any unexpected write or commit fails the test
	rows   []pluginRow
	ids    [][]string
}

func (tx *pluginReadTx) Rollback() error { return nil }
func (tx *pluginReadTx) QueryRow(context.Context, string, ...any) dbx.Row {
	row := tx.rows[0]
	tx.rows = tx.rows[1:]
	return row
}
func (tx *pluginReadTx) Query(context.Context, string, ...any) (dbx.Rows, error) {
	ids := tx.ids[0]
	tx.ids = tx.ids[1:]
	return &pluginChildRows{ids: ids}, nil
}

type pluginReadDB struct {
	dbx.DB
	tx *pluginReadTx
}

func (pluginReadDB) Dialect() string                         { return "postgres" }
func (d pluginReadDB) Begin(context.Context) (dbx.Tx, error) { return d.tx, nil }

func pluginFixture(t *testing.T, protocol, kind string) pluginDevice {
	t.Helper()
	t.Setenv("TP_SOURCE_DEPLOYMENT_ID", "unit")
	t.Setenv("TP_MODBUS_PLUGIN_TENANTS", "tenant-a")
	t.Setenv("TP_HTTP_PLUGIN_TENANTS", "tenant-a")
	t.Setenv("TP_"+protocol+"_PROVIDER_IDS", "unit-provider")
	d := pluginDevice{
		app:      pluginApplication{Tenant: normalizePrincipalID("tenant-a"), Device: kind + "-1", Generation: 4, Event: "event-" + kind},
		target:   runtimeowner.PluginTarget{ID: kind + "-1", Name: kind, Number: "DEV-" + kind, Kind: kind},
		template: "template-" + kind, parameters: json.RawMessage(`{}`),
	}
	params := `{"CommandRawList":[{"FunctionCode":3,"StartingAddress":0,"Interval":1}]}`
	switch {
	case kind == "gateway":
		params = `{}`
		d.parameters = json.RawMessage(`{"reg_pkg":"test-registration"}`)
	case kind == "subdevice":
		d.target.Parent, d.target.Address = "gateway-1", "7"
	case protocol == "HTTP":
		params = `{}`
		d.credential = "test-credential"
	default:
		t.Setenv("TP_MODBUS_DIRECT_ALLOWED_TENANTS", d.app.Tenant)
		t.Setenv("TP_MODBUS_DIRECT_ALLOWED_TARGETS", "10.0.0.7:502")
		d.parameters = json.RawMessage(`{"host":"10.0.0.7","port":502,"unitId":7}`)
	}
	d.config = json.RawMessage(fmt.Sprintf(`{"deviceKind":%q,"access":{"mode":"protocol_connector","protocol":%q,"providerId":"unit-provider","parameters":%s,"onlinePolicy":{"mode":"transport"}}}`, kind, protocol, params))
	if err := d.validate(); err != nil {
		t.Fatal(err)
	}
	var err error
	if d.desired, err = d.intent(); err != nil {
		t.Fatal(err)
	}
	if d.app.Digest, err = runtimeDesiredDigest(d.desired); err != nil {
		t.Fatal(err)
	}
	return d
}

func pluginDeviceRow(d pluginDevice) pluginRow {
	return pluginRow{d.target.Name, d.target.Number, d.target.Kind, int64(1), "enabled", "inactive", d.app.Generation, d.parameters, d.template, d.config, "enabled", json.RawMessage(nil), d.target.Parent, d.target.Address}
}

func TestPluginActivationRequiresCurrentExplicitIntent(t *testing.T) {
	d := pluginFixture(t, "MODBUS_TCP", "gateway")
	if bytes.Contains(d.desired, []byte("test-registration")) || bytes.Contains(d.desired, []byte("reg_pkg")) {
		t.Fatal("registration leaked to outbox")
	}
	cases := []struct {
		name   string
		mutate func(pluginRow, pluginRow)
		allow  bool
	}{
		{"pending", func(pluginRow, pluginRow) {}, true},
		{"applied", func(r, o pluginRow) { r[5] = "active"; o[3] = "applied" }, true},
		{"applied but inactive", func(_, o pluginRow) { o[3] = "applied" }, false},
		{"device disabled", func(r, _ pluginRow) { r[4] = "disabled" }, false},
		{"template disabled", func(r, _ pluginRow) { r[10] = "disabled" }, false},
		{"new generation", func(r, _ pluginRow) { r[6] = int64(5) }, false},
		{"new template", func(r, _ pluginRow) { r[8] = "replacement" }, false},
		{"new registration", func(r, _ pluginRow) { r[7] = json.RawMessage(`{"reg_pkg":"replacement"}`) }, false},
	}
	load := func(row, event pluginRow, activate bool) (*pluginDevice, error) {
		tx := &pluginReadTx{rows: []pluginRow{row, event}}
		return loadPluginDevice(context.Background(), tx, d.app.Tenant, d.app.Device, activate)
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			row, event := pluginDeviceRow(d), pluginRow{d.app.Event, "operation", d.desired, "pending"}
			tc.mutate(row, event)
			got, err := load(row, event, false)
			if tc.allow {
				if err != nil || got.app != d.app || got.target.Generation != d.app.Generation || got.target.Digest != d.app.Digest {
					t.Fatalf("lost current intent: %v", err)
				}
			} else if got != nil || !pluginRejected(err) {
				t.Fatalf("unexpected result: %v", err)
			}
		})
	}
	if _, err := load(pluginDeviceRow(d), nil, false); !pluginRejected(err) {
		t.Fatalf("unrequested device offered to plugin: %v", err)
	}
	if got, err := load(pluginDeviceRow(d), nil, true); err != nil || got.app.Event != "" || got.operation != "" {
		t.Fatalf("unexpected implicit activation: %v", err)
	}
}

func TestPluginActivationRechecksProtocolScope(t *testing.T) {
	direct := pluginFixture(t, "MODBUS_TCP", "standalone")
	t.Setenv("TP_MODBUS_DIRECT_ALLOWED_TENANTS", "")
	if direct.validate() == nil {
		t.Fatal("direct target usable after tenant removal")
	}
	t.Setenv("TP_MODBUS_DIRECT_ALLOWED_TENANTS", direct.app.Tenant)
	t.Setenv("TP_MODBUS_DIRECT_ALLOWED_TARGETS", "")
	if direct.validate() == nil {
		t.Fatal("direct target usable after removal")
	}
	meter := pluginFixture(t, "MODBUS_RTU", "subdevice")
	for _, addr := range []string{"", "0", "07", "248"} {
		bad := meter
		bad.target.Address = addr
		if bad.validate() == nil {
			t.Errorf("accepted station %q", addr)
		}
	}
	t.Setenv("TP_MODBUS_RTU_PROVIDER_IDS", "other")
	if meter.validate() == nil {
		t.Fatal("unauthorized RTU provider accepted")
	}
	http := pluginFixture(t, "HTTP", "standalone")
	if bytes.Contains(http.desired, []byte(http.credential)) {
		t.Fatal("credential identifier leaked to outbox")
	}
	t.Setenv("TP_HTTP_PLUGIN_TENANTS", "")
	if http.validate() == nil {
		t.Fatal("HTTP used Modbus tenant scope")
	}
	t.Setenv("TP_HTTP_PLUGIN_TENANTS", "tenant-a")
	http.credential = ""
	if http.validate() == nil {
		t.Fatal("missing credential accepted")
	}
}

func TestPluginConfirmationRejectsPartialAndStaleBatchesBeforeWrites(t *testing.T) {
	root := pluginFixture(t, "MODBUS_RTU", "gateway")
	child := pluginFixture(t, "MODBUS_RTU", "subdevice")
	identity := &pluginruntime.Identity{ServiceIdentifier: "MODBUS", InstanceID: "current"}
	parent, station := root.application(identity), child.application(identity)
	stale := station
	stale.Generation--
	wrongTenant := station
	wrongTenant.Tenant = normalizePrincipalID("tenant-b")
	oldInstall := child.application(&pluginruntime.Identity{InstanceID: "old"})
	original := db
	t.Cleanup(func() { db = original })
	newTx := func() *pluginReadTx {
		return &pluginReadTx{
			rows: []pluginRow{
				{root.app.Tenant},
				pluginDeviceRow(root), {root.app.Event, "op1", root.desired, "pending"},
				pluginDeviceRow(child), {child.app.Event, "op2", child.desired, "pending"},
			},
			ids: [][]string{{child.app.Device}},
		}
	}
	tx := newTx()
	tx.ids = append([][]string{{root.app.Device}}, tx.ids...)
	db = pluginReadDB{tx: tx}
	out, err := readPluginConfiguration(context.Background(), identity, "config", pluginRequest{Voucher: root.reg})
	if err != nil || out.Data == nil || !reflect.DeepEqual(out.Applications, []pluginApplication{parent, station}) {
		t.Fatalf("configuration did not supply the full ordered batch: %v", err)
	}
	for name, apps := range map[string][]pluginApplication{
		"partial":              {parent},
		"duplicate":            {parent, parent},
		"stale generation":     {parent, stale},
		"different tenant":     {parent, wrongTenant},
		"rotated installation": {parent, oldInstall},
		"extra device":         {parent, station, station},
	} {
		t.Run(name, func(t *testing.T) {
			db = pluginReadDB{tx: newTx()}
			err := confirmPluginBatch(context.Background(), nil, "", identity, apps)
			if !pluginRejected(err) {
				t.Fatalf("expected rejected batch, got %v", err)
			}
		})
	}
}

func TestPluginAppliedReceiptReplayIsReadOnly(t *testing.T) {
	d := pluginFixture(t, "MODBUS_TCP", "gateway")
	a := d.app
	receipt := runtimeReceipt{EventID: a.Event, TenantID: a.Tenant, DeviceID: a.Device, Generation: a.Generation, ContentDigest: a.Digest, State: runtimeReceiptApplied}
	apply := func(r runtimeReceipt) (runtimeReceiptOutcome, error) {
		tx := &pluginReadTx{rows: []pluginRow{{"operation", "applied", a.Generation, d.desired, pluginActivation}, {"succeeded"}}}
		return recordRuntimeReceiptTx(context.Background(), tx, r)
	}
	if result, err := apply(receipt); err != nil || !result.Replayed || result.OutboxState != "applied" || result.OperationState != "succeeded" {
		t.Fatalf("current exact replay: %+v, %v", result, err)
	}
	stale := receipt
	stale.Generation--
	if _, err := apply(stale); !pluginRejected(err) {
		t.Fatalf("stale replay: %v", err)
	}
	receipt.ContentDigest = d.application(&pluginruntime.Identity{InstanceID: "current"}).Digest
	if _, err := apply(receipt); !pluginRejected(err) {
		t.Fatalf("wire digest used as outbox digest: %v", err)
	}
}
