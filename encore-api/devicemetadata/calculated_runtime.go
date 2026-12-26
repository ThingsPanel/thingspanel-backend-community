package devicemetadata

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"encore.dev/beta/errs"
)

type CalcPreviewRequest struct {
	ModelID    string         `json:"modelID"`
	DeviceID   string         `json:"deviceID,omitempty"`
	Definition CalcDefinition `json:"definition"`
	Samples    []*float64     `json:"samples,omitempty"`
}

type CalcDeviceRequest struct {
	DeviceID string `query:"deviceID"`
}
type CalcDeviceResult struct {
	Items []CalcResult `json:"items"`
}

type calcReference struct{ modelID, key string }
type calcMember struct {
	id, external string
	direct       bool
	memberships  int
	definitions  map[calcReference]CalcDefinition
}

// The LEFT joins retain members with no active formula in the denominator.
// The published snapshot, not a mutable model draft, establishes compatibility.
const calcMemberSQL = `
 SELECT d.id::text,b.runtime_namespace,b.runtime_external_id,scope.direct,scope.links,
 c.model_id::text,c.active_definition
 FROM scope
 JOIN devices d ON d.tenant_id=$1 AND d.id=scope.device_id AND d.deleted_at IS NULL
 LEFT JOIN device_access_bindings b ON b.tenant_id=d.tenant_id AND b.device_id=d.id
 LEFT JOIN device_access_templates t ON t.tenant_id=b.tenant_id AND t.id=b.template_id AND t.deleted_at IS NULL AND t.configuration IS NOT NULL
 LEFT JOIN thing_model_snapshots s ON s.tenant_id=t.tenant_id AND s.thing_model_id=t.thing_model_id AND s.id=t.thing_model_snapshot_id AND s.canonical_snapshot
 LEFT JOIN thing_models m ON m.tenant_id=s.tenant_id AND m.id=s.thing_model_id AND m.deleted_at IS NULL AND m.status <> 'ARCHIVED'
 LEFT JOIN calculated_fields c ON c.tenant_id=m.tenant_id AND c.model_id=m.id AND c.active_published_revision=s.version AND d.id=ANY(c.active_device_ids)
 ORDER BY d.id,c.key LIMIT 10001`

func calcMembers(ctx context.Context, tx *sql.Tx, identity nativeDeviceReadIdentity, id string, group, descendants bool) ([]calcMember, error) {
	prefix := `WITH scope AS (SELECT $2::uuid AS device_id,true AS direct,1 AS links) `
	if group {
		prefix = nativeGroupSelectionCTE("$2", descendants) + `, scope AS (
    SELECT gm.device_id,bool_or(gm.group_id=$2::uuid) AS direct,count(*) AS links
    FROM device_group_members gm JOIN selected_groups g ON g.id=gm.group_id
    WHERE gm.tenant_id=$1 GROUP BY gm.device_id) `
	}
	rows, err := tx.QueryContext(ctx, prefix+calcMemberSQL, identity.tenantID, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var members []calcMember
	for n := 0; rows.Next(); n++ {
		if n >= 10000 {
			return nil, &errs.Error{Code: errs.ResourceExhausted, Message: "设备与计算字段组合超过 10000 条，请缩小范围"}
		}
		var device string
		var namespace, external, model *string
		var raw []byte
		var direct bool
		var links int
		if err = rows.Scan(&device, &namespace, &external, &direct, &links, &model, &raw); err != nil {
			return nil, err
		}
		if !identity.permits(device) {
			return nil, &errs.Error{Code: errs.PermissionDenied, Message: "缺少范围内的设备读取权限"}
		}
		if len(members) == 0 || members[len(members)-1].id != device {
			var ref *RuntimeRef
			if namespace != nil && external != nil {
				ref = &RuntimeRef{Namespace: *namespace, ExternalID: *external}
			}
			runtimeID, e := resolveRuntimeDeviceID(ref, device)
			if e != nil && e != errRuntimeUnregistered {
				return nil, e
			}
			members = append(members, calcMember{id: device, external: runtimeID, direct: direct, memberships: links, definitions: map[calcReference]CalcDefinition{}})
		}
		if model != nil {
			var d CalcDefinition
			if err = json.Unmarshal(raw, &d); err != nil {
				return nil, err
			}
			members[len(members)-1].definitions[calcReference{*model, d.Key}] = d
		}
	}
	return members, rows.Err()
}

func calcReadMembers(ctx context.Context, id nativeDeviceReadIdentity, members []calcMember, needed map[calcReference]bool) (map[string]calcSnapshot, error) {
	requested := map[string]map[calcSource]bool{}
	for _, member := range members {
		if member.external == "" {
			continue
		}
		for key, d := range member.definitions {
			if needed != nil && !needed[key] {
				continue
			}
			if requested[member.external] == nil {
				requested[member.external] = map[calcSource]bool{}
			}
			for _, input := range d.Inputs {
				requested[member.external][calcSource{input.Kind, input.Identifier}] = true
			}
		}
	}
	return calcSnapshots(ctx, id, requested)
}

//encore:api auth sensitive method=POST path=/api/v2/calculated-fields/preview
func (s *Service) PreviewCalculatedField(ctx context.Context, req *CalcPreviewRequest) (*CalcResult, error) {
	id, err := currentCalcManager()
	if err != nil {
		return nil, err
	}
	tx, err := beginTenantGroupTx(ctx, id.tenantID, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	model, err := calcContextTx(ctx, tx, id.tenantID, req.ModelID, false)
	if err != nil {
		return nil, err
	}
	if err = validateCalcDefinition(req.Definition, model.Fields); err != nil {
		return nil, err
	}
	if req.DeviceID == "" {
		samples := req.Samples
		if samples == nil {
			samples = make([]*float64, len(req.Definition.Inputs))
		}
		if len(samples) != len(req.Definition.Inputs) {
			return nil, invalidGroupQuery("样本数量与输入数量不符")
		}
		result := calcEvaluate(req.Definition, samples)
		return &result, nil
	}
	if req.Samples != nil {
		return nil, invalidGroupQuery("真实设备与手填样本不能同时使用")
	}
	if !slices.ContainsFunc(model.Devices, func(d CalcDevice) bool { return d.ID == req.DeviceID }) {
		return nil, &errs.Error{Code: errs.NotFound, Message: "设备未绑定当前物模型版本"}
	}
	members, err := calcMembers(ctx, tx, id.nativeDeviceReadIdentity, req.DeviceID, false, false)
	if err != nil {
		return nil, err
	}
	if len(members) != 1 {
		return nil, &errs.Error{Code: errs.NotFound, Message: "找不到设备"}
	}
	members[0].definitions = map[calcReference]CalcDefinition{{req.ModelID, req.Definition.Key}: req.Definition}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	snapshots, err := calcReadMembers(ctx, id.nativeDeviceReadIdentity, members, nil)
	if err != nil {
		return nil, err
	}
	result := calcCurrent(req.Definition, snapshots[members[0].external], time.Now())
	return &result, nil
}

//encore:api auth sensitive method=GET path=/api/v2/calculated-fields/device
func (s *Service) DeviceCalculatedFields(ctx context.Context, req *CalcDeviceRequest) (*CalcDeviceResult, error) {
	id, err := currentNativeDeviceReadIdentity()
	if err != nil {
		return nil, err
	}
	device, err := nativeReadUUID(req.DeviceID)
	if err != nil {
		return nil, err
	}
	if !id.permits(device) {
		return nil, &errs.Error{Code: errs.NotFound, Message: "找不到设备"}
	}
	tx, err := beginTenantGroupTx(ctx, id.tenantID, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	members, err := calcMembers(ctx, tx, id, device, false, false)
	if err != nil {
		return nil, err
	}
	if len(members) != 1 {
		return nil, &errs.Error{Code: errs.NotFound, Message: "找不到设备"}
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	snapshots, err := calcReadMembers(ctx, id, members, nil)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	out := &CalcDeviceResult{Items: []CalcResult{}}
	historyCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	for _, d := range members[0].definitions {
		r := calcCurrent(d, snapshots[members[0].external], now)
		calcHistory(historyCtx, id, members[0].external, &r, now)
		out.Items = append(out.Items, r)
	}
	slices.SortFunc(out.Items, func(a, b CalcResult) int { return strings.Compare(a.Definition.Key, b.Definition.Key) })
	return out, nil
}
