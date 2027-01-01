package main

import (
	"encoding/json"
	"fmt"
	"net/url"
)

// Check the current group before activation. The automation service stores
// only the ID and resolves the recipient set again at delivery time.
func (j *roomJob) checkGroup() *apiError {
	st := j.state
	if st.NotifyPolicyID == "" && st.NotifyRevision == 0 {
		return nil
	}
	if !roomID.MatchString(st.NotifyPolicyID) || st.NotifyRevision < 1 {
		return roomFail("通知组 ID 或修订无效")
	}
	r, e := j.c.call("GET", "/api/v2/notification-groups/"+st.NotifyPolicyID, nil, nil, "", newRequestID())
	if e != nil {
		return e
	}
	var v struct {
		Code int
		Data struct {
			ID       string
			Revision int
			Enabled  bool
			Bindings []json.RawMessage
		}
	}
	if json.Unmarshal(r.body, &v) != nil || v.Code != 200 || v.Data.ID != st.NotifyPolicyID || !v.Data.Enabled || v.Data.Revision != st.NotifyRevision || len(v.Data.Bindings) == 0 {
		return roomFail("通知组未启用、为空或修订已变化，停止操作")
	}
	return nil
}

func (j *roomJob) activeRule(core *client) *apiError {
	r, e := j.rollbackRule(core)
	if e != nil {
		return e
	}
	if !*r.Enabled || r.Version != j.state.EnabledVersion {
		return roomFail("启用状态或版本与本次项目不符，请先核实远端记录")
	}
	return nil
}

func (j *roomJob) arm(core *client) *apiError {
	j.stage = "arm-check"
	if j.state.EnabledVersion != 0 {
		return j.activeRule(core)
	}
	r, e := j.rollbackRule(core)
	if e != nil {
		return e
	}
	if *r.Enabled {
		return roomFail("规则已被外部启用，拒绝接管")
	}
	if !j.confirm {
		j.stage = "arm-plan"
		j.changes = append(j.changes, "alarm.enable")
		return nil
	}
	if e = j.checkGroup(); e != nil {
		return e
	}
	j.stage = "arm"
	key := j.key(fmt.Sprintf("enable-%d", r.Version))
	res, e := core.call("POST", "/v1/rules/"+r.ID+"/enabled", nil, roomObject{"version": r.Version, "enabled": true}, key, newRequestID())
	if e != nil {
		return e
	}
	var changed roomRuleSnapshot
	if json.Unmarshal(res.body, &changed) != nil || changed.ID != r.ID || changed.Enabled == nil || !*changed.Enabled || changed.Version != r.Version+1 {
		return &apiError{Code: "outcome_unknown", ExitCode: exitUnknownOutcome, Message: "未取得准确的启用版本，先人工核对规则，禁止直接重放"}
	}
	j.state.EnabledVersion = changed.Version
	// Any failed postcondition must attempt compensation without taking
	// ownership of a later revision, another device, or another operator's work.
	e = j.commit("alarm.enabled")
	if e == nil {
		e = j.activeRule(core)
	}
	if e == nil {
		e = j.checkGroup()
	}
	if e == nil {
		e = roomDashboardVerify(j.c, j.state.Dashboard, j.state.Device)
	}
	if e != nil {
		if re := j.rollback(true); re != nil {
			j.stage = "rollback-required"
			return &apiError{Code: "rollback_required", ExitCode: exitUnknownOutcome, Message: "上线后检查失败，无法确认回滚，请核对规则和版本", Hint: re.Code}
		}
		return &apiError{Code: "activation_rolled_back", ExitCode: exitError, Message: "上线后检查失败，已确认规则停用", Hint: e.Code}
	}
	j.stage = "armed"
	return nil
}

// Event-only publication must match the selected live, ready alarm policy.
func (j *roomJob) checkEventGroup() *apiError {
	if e := j.checkGroup(); e != nil {
		return e
	}
	st := j.state
	if st.NotifyPolicyID == "" {
		return nil
	}
	r, e := j.c.call("GET", "/api/v2/notification-policy-publications", url.Values{"nativeGroupId": {st.NotifyPolicyID}}, nil, "", newRequestID())
	if e != nil {
		return e
	}
	var v struct {
		Data struct {
			ID                string `json:"nativeGroupId"`
			Revision          int    `json:"groupRevision"`
			Effective         int    `json:"effectiveGroupRevision"`
			Published, Ready  bool
			Status, EventType string
		}
	}
	if json.Unmarshal(r.body, &v) != nil || v.Data.ID != st.NotifyPolicyID || v.Data.Revision != st.NotifyRevision || v.Data.Effective != st.NotifyRevision || !v.Data.Published || !v.Data.Ready || v.Data.Status != "published" || (v.Data.EventType != "" && v.Data.EventType != "alarm") {
		return roomFail("报警通知策略未发布、不可用或有效版本已变化")
	}
	return nil
}
