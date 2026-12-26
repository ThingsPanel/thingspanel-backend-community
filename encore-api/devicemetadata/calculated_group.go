package devicemetadata

import (
	"context"
	"database/sql"
	"math"
	"slices"
	"strings"
	"time"

	"encore.dev/beta/errs"
)

type CalcGroupRequest struct {
	GroupID            string `json:"groupID"`
	IncludeDescendants bool   `json:"includeDescendants"`
	ModelID            string `json:"modelID,omitempty"`
	Key                string `json:"key,omitempty"`
	Method             string `json:"method,omitempty"`
	Name               string `json:"name,omitempty"`
	Save               bool   `json:"save,omitempty"`
}
type CalcGroupField struct {
	ModelID string `json:"modelID"`
	Key     string `json:"key"`
	Name    string `json:"name"`
	Unit    string `json:"unit"`
}
type CalcSummary struct {
	ModelID            string   `json:"modelID"`
	Key                string   `json:"key"`
	Name               string   `json:"name"`
	Method             string   `json:"method"`
	IncludeDescendants bool     `json:"includeDescendants"`
	Unit               string   `json:"unit"`
	Valid              int      `json:"valid"`
	Expected           int      `json:"expected"`
	Memberships        int      `json:"memberships"`
	Quality            string   `json:"quality"`
	Value              *float64 `json:"value"`
}
type CalcGroupResult struct {
	Expected    int              `json:"expected"`
	Memberships int              `json:"memberships"`
	Fields      []CalcGroupField `json:"fields"`
	Saved       []CalcSummary    `json:"saved"`
	Result      *CalcSummary     `json:"result,omitempty"`
}

func calcScope(members []calcMember, descendants bool) *CalcGroupResult {
	out := &CalcGroupResult{Fields: []CalcGroupField{}, Saved: []CalcSummary{}}
	seen := map[calcReference]bool{}
	for _, member := range members {
		if !descendants && !member.direct {
			continue
		}
		out.Expected++
		if descendants {
			out.Memberships += member.memberships
		} else {
			out.Memberships++
		}
		for ref, d := range member.definitions {
			if !seen[ref] {
				seen[ref] = true
				out.Fields = append(out.Fields, CalcGroupField{ref.modelID, ref.key, d.Name, d.Unit})
			}
		}
	}
	slices.SortFunc(out.Fields, func(a, b CalcGroupField) int { return strings.Compare(a.ModelID+a.Key, b.ModelID+b.Key) })
	return out
}

func calcSummarize(req CalcGroupRequest, members []calcMember, snapshots map[string]calcSnapshot, now time.Time) CalcSummary {
	r := CalcSummary{ModelID: req.ModelID, Key: req.Key, Method: req.Method, Name: req.Name, IncludeDescendants: req.IncludeDescendants, Quality: "WAITING"}
	var total float64
	for _, member := range members {
		if !req.IncludeDescendants && !member.direct {
			continue
		}
		r.Expected++
		if req.IncludeDescendants {
			r.Memberships += member.memberships
		} else {
			r.Memberships++
		}
		d, ok := member.definitions[calcReference{req.ModelID, req.Key}]
		if !ok {
			continue
		}
		r.Unit = d.Unit
		current := calcCurrent(d, snapshots[member.external], now)
		if current.Quality != "GOOD" {
			continue
		}
		value := *current.Value
		switch req.Method {
		case "sum", "avg":
			total += value
		case "min":
			if r.Valid == 0 || value < total {
				total = value
			}
		case "max":
			if r.Valid == 0 || value > total {
				total = value
			}
		case "count":
			total++
		}
		r.Valid++
	}
	if req.Method == "count" {
		r.Unit = "台"
	}
	if r.Valid == 0 {
		return r
	}
	if req.Method == "avg" {
		total /= float64(r.Valid)
	}
	if math.IsInf(total, 0) || math.IsNaN(total) {
		r.Quality = "ERROR"
		return r
	}
	r.Value = &total
	r.Quality = "GOOD"
	if r.Valid < r.Expected {
		r.Quality = "PARTIAL"
	}
	return r
}

func calcSavedGroups(ctx context.Context, tx *sql.Tx, tenant, group string) ([]CalcGroupRequest, error) {
	rows, err := tx.QueryContext(ctx, `SELECT name,include_descendants,model_id::text,key,method FROM calculated_group_fields WHERE tenant_id=$1 AND group_id=$2 ORDER BY name`, tenant, group)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []CalcGroupRequest
	for rows.Next() {
		req := CalcGroupRequest{GroupID: group}
		if err = rows.Scan(&req.Name, &req.IncludeDescendants, &req.ModelID, &req.Key, &req.Method); err != nil {
			return nil, err
		}
		result = append(result, req)
	}
	return result, rows.Err()
}

func calcValidateGroup(req CalcGroupRequest, out *CalcGroupResult, saved []CalcGroupRequest) (bool, error) {
	if !req.Save && req.ModelID == "" && req.Key == "" {
		return false, nil
	}
	if !slices.Contains([]string{"sum", "avg", "min", "max", "count"}, req.Method) {
		return false, invalidGroupQuery("请指定汇总方式")
	}
	if req.Save {
		if !validAccessTemplateText(req.Name, 1, 128, true) || strings.TrimSpace(req.Name) != req.Name {
			return false, invalidGroupQuery("请填写分组计算字段名称")
		}
		for _, prev := range saved {
			if prev.Name != req.Name {
				continue
			}
			if prev.Method == req.Method && prev.ModelID == req.ModelID && prev.Key == req.Key && prev.IncludeDescendants == req.IncludeDescendants {
				return false, nil
			}
			return false, &errs.Error{Code: errs.AlreadyExists, Message: "同名分组计算字段已存在，请改名"}
		}
	}
	if !slices.ContainsFunc(out.Fields, func(f CalcGroupField) bool { return f.Key == req.Key && f.ModelID == req.ModelID }) {
		return false, invalidGroupQuery("当前范围没有绑定该物模型计算字段的设备")
	}
	if req.Save && len(saved) >= 100 {
		return false, &errs.Error{Code: errs.ResourceExhausted, Message: "单组最多保存 100 条汇总"}
	}
	return req.Save, nil
}

//encore:api auth sensitive method=POST path=/api/v2/calculated-fields/group
func (s *Service) GroupCalculatedFields(ctx context.Context, req *CalcGroupRequest) (*CalcGroupResult, error) {
	if _, err := groupPrincipalForRead(); err != nil {
		return nil, err
	}
	id, err := currentNativeDeviceReadIdentity()
	if err != nil {
		return nil, err
	}
	group, err := nativeReadUUID(req.GroupID)
	if err != nil {
		return nil, err
	}
	var actor string
	if req.Save {
		principal, e := groupPrincipalForWrite()
		if e != nil {
			return nil, e
		}
		actor = principal.subjectID
	}
	tx, err := beginTenantGroupTx(ctx, id.tenantID, &sql.TxOptions{ReadOnly: !req.Save, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err = requireNativeGroupRead(ctx, tx, id.tenantID, group); err != nil {
		return nil, err
	}
	saved, err := calcSavedGroups(ctx, tx, id.tenantID, group)
	if err != nil {
		return nil, err
	}
	descendants := req.IncludeDescendants
	needed := map[calcReference]bool{}
	for _, spec := range saved {
		descendants = descendants || spec.IncludeDescendants
		needed[calcReference{spec.ModelID, spec.Key}] = true
	}
	members, err := calcMembers(ctx, tx, id, group, true, descendants)
	if err != nil {
		return nil, err
	}
	out := calcScope(members, req.IncludeDescendants)
	insert, err := calcValidateGroup(*req, out, saved)
	if err != nil {
		return nil, err
	}
	if req.Key != "" {
		needed[calcReference{req.ModelID, req.Key}] = true
	}
	snapshots, err := calcReadMembers(ctx, id, members, needed)
	if err != nil {
		return nil, err
	}
	if insert {
		res, e := tx.ExecContext(ctx, `INSERT INTO calculated_group_fields(tenant_id,group_id,name,include_descendants,model_id,key,method,created_by)
  VALUES ($1,$2,$3,$4,$5,$6,$7,$8) ON CONFLICT DO NOTHING`, id.tenantID, group, req.Name, req.IncludeDescendants, req.ModelID, req.Key, req.Method, actor)
		if e != nil {
			return nil, e
		}
		if n, e := res.RowsAffected(); e != nil || n != 1 {
			return nil, &errs.Error{Code: errs.Aborted, Message: "分组汇总已变更，请刷新重试"}
		}
		saved = append(saved, *req)
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	now := time.Now()
	if req.Key != "" {
		summary := calcSummarize(*req, members, snapshots, now)
		out.Result = &summary
	}
	for _, spec := range saved {
		out.Saved = append(out.Saved, calcSummarize(spec, members, snapshots, now))
	}
	return out, nil
}
