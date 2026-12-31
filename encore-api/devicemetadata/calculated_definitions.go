package devicemetadata

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"strings"

	"encore.app/internal/authz"
	"encore.app/l1-access/authn"
	"github.com/ThingsPanel/thingspanel-common-components/pkg/devicemanagement/thingmodel/core"
	"encore.dev/beta/errs"
)

type CalcInput struct {
	Kind       string `json:"kind"`
	Identifier string `json:"identifier"`
	Unit       string `json:"unit"`
}
type CalcDefinition struct {
	ForgetMapping bool        `json:"forgetMapping,omitempty"`
	Key           string      `json:"key"`
	Name          string      `json:"name"`
	Unit          string      `json:"unit"`
	Output        string      `json:"output"`
	Operation     string      `json:"operation"`
	Expression    string      `json:"expression"`
	Inputs        []CalcInput `json:"inputs"`
}
type CalcField struct {
	Kind        string `json:"kind"`
	Identifier  string `json:"identifier"`
	Unit        string `json:"unit"`
	Name        string `json:"name"`
	Description string `json:"description"`
	ValueType   string `json:"valueType"`
}
type CalcDevice struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	TemplateID   string `json:"templateID"`
	TemplateName string `json:"templateName"`
}
type CalcEntry struct {
	Definition              CalcDefinition `json:"definition"`
	Revision                int64          `json:"revision"`
	Published               bool           `json:"published"`
	DeviceIDs               []string       `json:"deviceIDs"`
	DraftRevision           int64          `json:"draftRevision"`
	PublishedRevision       int64          `json:"publishedRevision"`
	Compatible              bool           `json:"compatible"`
	ActiveDeviceIDs         []string       `json:"activeDeviceIDs"`
	ActivePublishedRevision int64          `json:"activePublishedRevision"`
}
type CalcContext struct {
	ModelID           string       `json:"modelID"`
	DraftRevision     int64        `json:"draftRevision"`
	PublishedRevision int64        `json:"publishedRevision"`
	CanApply          bool         `json:"canApply"`
	Fields            []CalcField  `json:"fields"`
	Devices           []CalcDevice `json:"devices"`
	Definitions       []CalcEntry  `json:"definitions"`
}
type CalcContextRequest struct {
	ModelID string `query:"modelID"`
}
type CalcSaveRequest struct {
	RequestID         string         `json:"requestID"`
	ModelID           string         `json:"modelID"`
	DraftRevision     int64          `json:"draftRevision"`
	PublishedRevision int64          `json:"publishedRevision"`
	ExpectedRevision  int64          `json:"expectedRevision"`
	Publish           bool           `json:"publish"`
	DeviceIDs         []string       `json:"deviceIDs"`
	Definition        CalcDefinition `json:"definition"`
}
type CalcSaveResult struct {
	Revision  int64    `json:"revision"`
	Published bool     `json:"published"`
	DeviceIDs []string `json:"deviceIDs"`
}

func currentCalcManager() (nativeDeviceWriteIdentity, error) {
	id, err := currentNativeDeviceWriteIdentity(true)
	if err != nil {
		return id, err
	}
	data := authn.CurrentData()
	if !authz.Can(data, "template", "read") || !authz.Can(data, "template", "write") {
		return id, &errs.Error{Code: errs.PermissionDenied, Message: "需要设备模板管理权限"}
	}
	return id, nil
}

//encore:api auth sensitive method=GET path=/api/v2/calculated-fields/context
func (s *Service) CalculatedFieldContext(ctx context.Context, req *CalcContextRequest) (*CalcContext, error) {
	id, err := currentCalcManager()
	if err != nil {
		return nil, err
	}
	tx, err := beginTenantGroupTx(ctx, id.tenantID, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	return calcContextTx(ctx, tx, id.tenantID, req.ModelID, false)
}

func calcContextTx(ctx context.Context, tx *sql.Tx, tenantID, modelID string, lock bool) (*CalcContext, error) {
	if id, e := nativeReadUUID(modelID); e != nil || id != modelID {
		return nil, invalidGroupQuery("物模型 ID 无效")
	}
	c := &CalcContext{ModelID: modelID, Fields: []CalcField{}, Devices: []CalcDevice{}, Definitions: []CalcEntry{}}
	var modelJSON []byte
	var digest string
	query := `SELECT m.draft_revision,m.published_revision,m.canonical_model->'model',COALESCE(s.canonical_checksum,'')
 FROM thing_models m LEFT JOIN thing_model_snapshots s ON s.tenant_id=m.tenant_id AND s.thing_model_id=m.id AND s.id=m.current_snapshot_id AND s.version=m.published_revision AND s.canonical_snapshot
 WHERE m.tenant_id=$1 AND m.id=$2 AND m.deleted_at IS NULL AND m.canonical_model IS NOT NULL AND m.status <> 'ARCHIVED'`
	if lock {
		query += " FOR UPDATE OF m"
	}
	err := tx.QueryRowContext(ctx, query, tenantID, modelID).Scan(&c.DraftRevision, &c.PublishedRevision, &modelJSON, &digest)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, &errs.Error{Code: errs.NotFound, Message: "找不到物模型"}
	}
	if err != nil {
		return nil, err
	}
	var m core.Model
	if err = json.Unmarshal(modelJSON, &m); err != nil {
		return nil, err
	}
	if string(m.ID) != modelID || string(m.TenantID) != tenantID || int64(m.DraftRevision) != c.DraftRevision || int64(m.PublishedRevision) != c.PublishedRevision {
		return nil, &errs.Error{Code: errs.FailedPrecondition, Message: "物模型版本不一致"}
	}
	// The legacy replacement command retains PUBLISHED status even when the
	// semantic draft differs. Compare with the immutable snapshot instead.
	if m.PublishedRevision > 0 {
		m.PublishedRevision--
		snapshot, e := core.BuildSnapshot(m, "compare")
		c.CanApply = e == nil && snapshot.Checksum == digest
	}
	for _, f := range m.Fields {
		if (f.Kind != core.FieldTelemetry && f.Kind != core.FieldAttribute) || f.ValueType == nil || !f.Access.Read {
			continue
		}
		switch f.ValueType.Kind {
		case core.ScalarInt, core.ScalarFloat, core.ScalarNumber:
		default:
			continue
		}
		field := CalcField{Kind: string(f.Kind), Identifier: f.Identifier, Name: f.Name.Default, Unit: f.Unit, ValueType: string(f.ValueType.Kind)}
		if f.Description != nil {
			field.Description = f.Description.Default
		}
		c.Fields = append(c.Fields, field)
	}
	if c.CanApply {
		q := `SELECT d.id::text,d.name,t.id::text,t.name
 FROM devices d JOIN device_access_bindings b ON b.tenant_id=d.tenant_id AND b.device_id=d.id
 JOIN device_access_templates t ON t.tenant_id=b.tenant_id AND t.id=b.template_id
 JOIN thing_model_snapshots s ON s.tenant_id=t.tenant_id AND s.thing_model_id=t.thing_model_id AND s.id=t.thing_model_snapshot_id
 WHERE d.tenant_id=$1 AND t.thing_model_id=$2 AND s.version=$3 AND s.canonical_snapshot
 AND d.deleted_at IS NULL AND t.deleted_at IS NULL AND t.configuration IS NOT NULL ORDER BY d.id`
		if lock {
			q += " FOR SHARE OF d,b,t"
		}
		rows, e := tx.QueryContext(ctx, q, tenantID, modelID, c.PublishedRevision)
		if e != nil {
			return nil, e
		}
		defer rows.Close()
		for rows.Next() {
			var device CalcDevice
			if e = rows.Scan(&device.ID, &device.Name, &device.TemplateID, &device.TemplateName); e != nil {
				return nil, e
			}
			c.Devices = append(c.Devices, device)
		}
		if e = rows.Err(); e != nil {
			return nil, e
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT revision,definition,published,array_to_json(device_ids),draft_revision,published_revision,array_to_json(active_device_ids),active_published_revision
 FROM calculated_fields WHERE tenant_id=$1 AND model_id=$2 ORDER BY key`, tenantID, modelID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var item CalcEntry
		var definition, ids, active []byte
		if err = rows.Scan(&item.Revision, &definition, &item.Published, &ids, &item.DraftRevision, &item.PublishedRevision, &active, &item.ActivePublishedRevision); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(definition, &item.Definition); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(ids, &item.DeviceIDs); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(active, &item.ActiveDeviceIDs); err != nil {
			return nil, err
		}
		item.Compatible = item.DraftRevision == c.DraftRevision && item.PublishedRevision == c.PublishedRevision
		c.Definitions = append(c.Definitions, item)
	}
	return c, rows.Err()
}

var (
	calcKeyPattern = regexp.MustCompile("^[a-z][a-z0-9_]{0,63}$")
	calcAC         = regexp.MustCompile(`(?i)交流|(^|[^a-z])ac([^a-z]|$)`)
	calcSupply     = regexp.MustCompile(`(?i)供水|\bsupply\b`)
	calcReturn     = regexp.MustCompile(`(?i)回水|\breturn\b`)
)

func validateCalcDefinition(d CalcDefinition, fields []CalcField) error {
	if !calcKeyPattern.MatchString(d.Key) || !validAccessTemplateText(d.Name, 1, 128, true) || len(d.Unit) > 128 || strings.TrimSpace(d.Unit) != d.Unit || (d.Output != "TELEMETRY" && d.Output != "ATTRIBUTE") {
		return invalidGroupQuery("请检查计算字段名称、标识、单位及输出类型")
	}
	if len(d.Inputs) > 16 {
		return invalidGroupQuery("最多选择 16 个输入")
	}
	for i, in := range d.Inputs {
		valid := false
		for _, f := range fields {
			if f.Identifier == in.Identifier && f.Kind == in.Kind && f.Unit == in.Unit {
				// Explicit evidence against a template overrides a manual pick.
				// Opaque labels are still allowed after the user chooses them.
				evidence := f.Name + " " + f.Description
				if d.Operation == "dc_power" && calcAC.MatchString(evidence) {
					return invalidGroupQuery("输入含交流标记，不能用于直流功率，请核实测点或使用自定义公式")
				}
				if d.Operation == "temperature_delta" && ((i == 0 && calcSupply.MatchString(evidence)) || (i == 1 && calcReturn.MatchString(evidence))) {
					return invalidGroupQuery("温差按回水减供水计算，反向计算请使用两值之差")
				}
				valid = true
				break
			}
		}
		if !valid {
			return invalidGroupQuery("输入不存在、不可读、不是数值或单位已变更，请重新选择")
		}
	}
	return validateCalculation(d)
}

//encore:api auth sensitive method=POST path=/api/v2/calculated-fields/save
func (s *Service) SaveCalculatedField(ctx context.Context, req *CalcSaveRequest) (*CalcSaveResult, error) {
	id, err := currentCalcManager()
	if err != nil {
		return nil, err
	}
	return saveCalculatedField(ctx, id, req)
}

func validateCalcSave(c *CalcContext, req *CalcSaveRequest) error {
	if req.DraftRevision != c.DraftRevision || req.PublishedRevision != c.PublishedRevision {
		return &errs.Error{Code: errs.Aborted, Message: "物模型已变化，请刷新后重新选择输入"}
	}
	if err := validateCalcDefinition(req.Definition, c.Fields); err != nil {
		return err
	}
	var current int64
	for _, item := range c.Definitions {
		if item.Definition.Key != req.Definition.Key {
			continue
		}
		current = item.Revision
		if item.ActivePublishedRevision != 0 && (item.ActivePublishedRevision != c.PublishedRevision || item.Definition.Output != req.Definition.Output || item.Definition.Unit != req.Definition.Unit) {
			return &errs.Error{Code: errs.FailedPrecondition, Message: "不能覆盖其他模型版本或变更已生效字段的输出类型和单位，请使用新标识"}
		}
	}
	if req.ExpectedRevision != current {
		return &errs.Error{Code: errs.Aborted, Message: "标识已存在或计算字段被修改，请刷新后重试"}
	}
	if req.Publish && (!c.CanApply || len(req.DeviceIDs) == 0) {
		return &errs.Error{Code: errs.FailedPrecondition, Message: "请先发布物模型，并选择绑定该版本的设备"}
	}
	available := make(map[string]bool, len(c.Devices))
	for _, d := range c.Devices {
		available[d.ID] = true
	}
	for _, id := range req.DeviceIDs {
		if !available[id] {
			return &errs.Error{Code: errs.FailedPrecondition, Message: "设备不可用、绑定已变更或重复选择，请刷新后重试"}
		}
		delete(available, id)
	}
	return nil
}

func saveCalculatedField(ctx context.Context, id nativeDeviceWriteIdentity, req *CalcSaveRequest) (*CalcSaveResult, error) {
	if req == nil || !validAccessTemplateText(req.RequestID, 8, 128, true) || len(req.DeviceIDs) > 10000 || len(req.Definition.Inputs) > 16 {
		return nil, invalidGroupQuery("请求标识无效，或超出 10000 台设备、16 个输入的限制")
	}
	tx, err := beginTenantGroupTx(ctx, id.tenantID, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	command, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	// Serialize requests on the same idempotency key before the model lock.
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "calc:"+id.tenantID+":"+id.subjectID+":"+req.RequestID); err != nil {
		return nil, err
	}
	var same bool
	var resultJSON []byte
	err = tx.QueryRowContext(ctx, `SELECT command=$4::jsonb,result FROM calculated_field_receipts
 WHERE tenant_id=$1 AND subject_id=$2 AND request_id=$3`, id.tenantID, id.subjectID, req.RequestID, string(command)).Scan(&same, &resultJSON)
	if err == nil {
		if !same {
			return nil, &errs.Error{Code: errs.Aborted, Message: "请求标识已用于其他内容，请重新提交"}
		}
		var result CalcSaveResult
		if err = json.Unmarshal(resultJSON, &result); err != nil {
			return nil, err
		}
		return &result, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	c, err := calcContextTx(ctx, tx, id.tenantID, req.ModelID, true)
	if err != nil {
		return nil, err
	}
	if err = validateCalcSave(c, req); err != nil {
		return nil, err
	}
	def, err := json.Marshal(req.Definition)
	if err != nil {
		return nil, err
	}
	// IDs have been compared against canonical UUIDs from the locked binding
	// rows. The entire target set is persisted in the same row as the formula.
	targets := "{" + strings.Join(req.DeviceIDs, ",") + "}"
	result := &CalcSaveResult{Revision: req.ExpectedRevision + 1, Published: req.Publish, DeviceIDs: append([]string{}, req.DeviceIDs...)}
	_, err = tx.ExecContext(ctx, `INSERT INTO calculated_fields
 (tenant_id,model_id,key,revision,draft_revision,published_revision,definition,device_ids,published,
 active_definition,active_device_ids,active_published_revision)
 VALUES ($1,$2,$3,$4,$5,$6,$7::jsonb,$8::uuid[],$9,
 CASE WHEN $9 THEN $7::jsonb END,CASE WHEN $9 THEN $8::uuid[] ELSE '{}'::uuid[] END,CASE WHEN $9 THEN $6::bigint ELSE 0 END)
 ON CONFLICT (tenant_id,model_id,key) DO UPDATE SET
 revision=excluded.revision,draft_revision=excluded.draft_revision,published_revision=excluded.published_revision,
 definition=excluded.definition,device_ids=excluded.device_ids,published=excluded.published,
 active_definition=CASE WHEN excluded.published THEN excluded.definition ELSE calculated_fields.active_definition END,
 active_device_ids=CASE WHEN excluded.published THEN excluded.device_ids ELSE calculated_fields.active_device_ids END,
 active_published_revision=CASE WHEN excluded.published THEN excluded.published_revision ELSE calculated_fields.active_published_revision END`,
		id.tenantID, req.ModelID, req.Definition.Key, result.Revision, c.DraftRevision, c.PublishedRevision, string(def), targets, req.Publish)
	if err != nil {
		return nil, err
	}
	resultJSON, err = json.Marshal(result)
	if err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO calculated_field_receipts(tenant_id,subject_id,request_id,command,result) VALUES($1,$2,$3,$4::jsonb,$5::jsonb)`, id.tenantID, id.subjectID, req.RequestID, string(command), string(resultJSON)); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return result, nil
}
