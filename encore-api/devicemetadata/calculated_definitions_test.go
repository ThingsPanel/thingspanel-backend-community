package devicemetadata

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"encore.app/l1-access/authn"
	"encore.app/thingmodel/core"
	"encore.dev/beta/auth"
	"encore.dev/beta/errs"
	"encore.dev/et"
	"github.com/google/uuid"
)

func TestCalculatedFieldAuthority(t *testing.T) {
	defer et.OverrideAuthInfo("", nil)
	for _, tc := range []struct {
		role string
		ids  []string
		want bool
	}{
		{"TENANT_ADMIN", nil, true}, {"TENANT_VIEWER", nil, false}, {"TENANT_ADMIN", []string{uuid.NewString()}, false},
	} {
		data := &authn.Data{UserID: uuid.NewString(), TenantID: testTenantID(), Roles: []string{tc.role}, AuthorizedDeviceIDs: tc.ids}
		et.OverrideAuthInfo(auth.UID(data.UserID), data)
		_, err := currentCalcManager()
		if (err == nil) != tc.want {
			t.Fatalf("role=%s scope=%v: %v", tc.role, tc.ids, err)
		}
	}
}

func TestCalculatedFieldDraftPublicationAndRetry(t *testing.T) {
	requireDeviceGroupPostgres(t)
	ctx := context.Background()
	tenant, modelID, snapshotID := testTenantID(), uuid.NewString(), uuid.NewString()
	id := nativeWriteIdentity(tenant)
	m := core.Model{TenantID: core.TenantID(tenant), ID: core.ModelID(modelID), Name: "盐析槽", DraftRevision: 1}
	for _, key := range []string{"x9", "q4"} {
		m.Fields = append(m.Fields, core.Field{Kind: core.FieldTelemetry, Identifier: key, Unit: "g/L", Name: core.I18nString{Default: key}, ValueType: &core.ValueType{Kind: core.ScalarFloat}, Access: core.Access{Read: true}})
	}
	snapshot, err := core.BuildSnapshot(m, core.SnapshotID(snapshotID))
	if err != nil {
		t.Fatal(err)
	}
	storeModel := func(insert bool) {
		t.Helper()
		canonical, err := json.Marshal(map[string]any{"schema_version": 1, "model": m})
		if err != nil {
			t.Fatal(err)
		}
		if insert {
			_, err = db.Exec(ctx, `INSERT INTO thing_models(id,tenant_id,name,canonical_model,draft_revision) VALUES($1,$2,$3,$4::jsonb,1)`, modelID, tenant, m.Name, string(canonical))
		} else {
			_, err = db.Exec(ctx, `UPDATE thing_models SET status='PUBLISHED',current_snapshot_id=$3,canonical_model=$4::jsonb,draft_revision=$5,published_revision=1 WHERE tenant_id=$1 AND id=$2`, tenant, modelID, snapshotID, string(canonical), int64(m.DraftRevision))
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	storeModel(true)
	t.Cleanup(func() {
		for _, table := range []string{"calculated_fields", "calculated_field_receipts"} {
			if _, e := db.Exec(ctx, "DELETE FROM "+table+" WHERE tenant_id=$1", tenant); e != nil {
				t.Error(e)
			}
		}
		cleanupNativeTemplateBindingMutableRows(t, ctx, tenant)
	})
	read := func() *CalcContext {
		t.Helper()
		tx, e := beginTenantGroupTx(ctx, tenant, nil)
		if e != nil {
			t.Fatal(e)
		}
		defer tx.Rollback()
		c, e := calcContextTx(ctx, tx, tenant, modelID, false)
		if e != nil {
			t.Fatal(e)
		}
		return c
	}
	req := &CalcSaveRequest{RequestID: uuid.NewString(), ModelID: modelID, DraftRevision: 1, Definition: CalcDefinition{
		Name: "盐析浓差", Key: "delta_salt", Unit: "g/L", Output: "ATTRIBUTE", Operation: "difference", Expression: "A-B",
		Inputs: []CalcInput{{"TELEMETRY", "x9", "g/L"}, {"TELEMETRY", "q4", "g/L"}},
	}}
	if result, e := saveCalculatedField(ctx, id, req); e != nil || result.Revision != 1 || result.Published {
		t.Fatalf("save draft: %+v %v", result, e)
	}
	if _, e := saveCalculatedField(ctx, nativeWriteIdentity(testTenantID()), req); errs.Code(e) != errs.NotFound {
		t.Fatalf("tenant isolation: %v", e)
	}
	if _, err = db.Exec(ctx, `INSERT INTO thing_model_snapshots(id,tenant_id,thing_model_id,version,content,published_by,canonical_snapshot,canonical_content,canonical_checksum,resources_content,resources_revision,resources_checksum)
 VALUES($1,$2,$3,1,$4::jsonb,$5,true,$6,$7,'{"profile":{}}',0,$8)`, snapshotID, tenant, modelID, string(snapshot.Content), uuid.NewString(), snapshot.Content, snapshot.Checksum, strings.Repeat("b", 64)); err != nil {
		t.Fatal(err)
	}
	m.PublishedRevision = 1
	storeModel(false)
	create, e := createNativeTemplate(ctx, nativeTemplateWriteTestIdentity(tenant), uuid.NewString(), nativeTemplateWriteTestBody(t, "calc-"+modelID, nativeTemplateBindingConfiguration(modelID, 1)), "calculation-test", validateNativeDeviceConfiguration, nil)
	if e != nil {
		t.Fatal(e)
	}
	template := nativeTemplateWriteTestResult(t, create)
	device := createNativeTemplateBoundDevice(t, ctx, tenant, template.ID, "calc-bound")
	if c := read(); !c.CanApply || len(c.Devices) != 1 || c.Devices[0].ID != device.ID || c.Definitions[0].Compatible {
		t.Fatalf("binding after publication: %+v", c)
	}
	req.Publish = true
	req.ExpectedRevision = 1
	req.PublishedRevision = 1
	req.RequestID = uuid.NewString()
	req.DeviceIDs = []string{device.ID, uuid.NewString()}
	if _, e = saveCalculatedField(ctx, id, req); errs.Code(e) != errs.FailedPrecondition {
		t.Fatalf("partial save should fail: %v", e)
	}
	if item := read().Definitions[0]; item.Revision != 1 || item.ActivePublishedRevision != 0 {
		t.Fatal("failed save changed publication")
	}
	req.DeviceIDs = req.DeviceIDs[:1]
	for range 2 {
		result, e := saveCalculatedField(ctx, id, req)
		if e != nil || result.Revision != 2 || !result.Published || result.DeviceIDs[0] != device.ID {
			t.Fatalf("publish or replay: %+v %v", result, e)
		}
	}
	req.Publish = false
	if _, e = saveCalculatedField(ctx, id, req); errs.Code(e) != errs.Aborted {
		t.Fatalf("changed payload replay: %v", e)
	}
	req.RequestID = uuid.NewString()
	if _, e = saveCalculatedField(ctx, id, req); errs.Code(e) != errs.Aborted {
		t.Fatalf("stale revision: %v", e)
	}
	req.ExpectedRevision = 2
	req.DeviceIDs = nil
	req.Definition.Inputs[0], req.Definition.Inputs[1] = req.Definition.Inputs[1], req.Definition.Inputs[0]
	if _, e = saveCalculatedField(ctx, id, req); e != nil {
		t.Fatal(e)
	}
	if item := read().Definitions[0]; item.Published || item.ActivePublishedRevision != 1 || item.ActiveDeviceIDs[0] != device.ID {
		t.Fatal("draft displaced active version")
	}
	m.Fields[0].Unit = "mg/L"
	m.DraftRevision++
	storeModel(false)
	if c := read(); c.CanApply || c.Definitions[0].Compatible || c.Definitions[0].Revision != 3 {
		t.Fatal("legacy draft replacement incorrectly changed calculation or allowed stale mapping")
	}
}

func TestCalculatedFieldConflictingEvidence(t *testing.T) {
	d := CalcDefinition{Name: "输出", Key: "output", Operation: "dc_power", Expression: "A*B/1000", Unit: "kW", Output: "TELEMETRY", Inputs: []CalcInput{{"TELEMETRY", "a9", "V"}, {"TELEMETRY", "b8", "A"}}}
	fields := []CalcField{{Kind: "TELEMETRY", Identifier: "a9", Unit: "V", Name: "Vacuum"}, {Kind: "TELEMETRY", Identifier: "b8", Unit: "A"}}
	if err := validateCalcDefinition(d, fields); err != nil {
		t.Fatal(err)
	}
	for _, desc := range []string{"交流电流", "测量 AC 电流", "input_ac_current"} {
		fields[1].Description = desc
		if err := validateCalcDefinition(d, fields); err == nil {
			t.Fatalf("accepted conflict %q", desc)
		}
	}
	d.Operation = "temperature_delta"
	d.Expression = "A-B"
	d.Unit = "℃"
	for i := range fields {
		fields[i].Unit = "℃"
		fields[i].Description = ""
		d.Inputs[i].Unit = "℃"
	}
	fields[0].Name = "供水"
	fields[1].Name = "回水"
	if err := validateCalcDefinition(d, fields); err == nil {
		t.Fatal("accepted reversed water temperature")
	}
	d.Operation = "difference"
	if err := validateCalcDefinition(d, fields); err != nil {
		t.Fatalf("explicit reverse difference: %v", err)
	}
}
