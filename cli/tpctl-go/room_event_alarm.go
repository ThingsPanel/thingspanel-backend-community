package main

import (
	"encoding/json"
	"fmt"
	"reflect"
)

const roomEventMode = "event-v1"
const roomDetectorMode = "detector-v1"

// The event-only API validates the referenced policy is enabled when the timed
// link is created. Apply therefore drafts only the policy. Arm, after explicit
// confirmation, creates the disabled scoped link and enables it last.
func roomEventBodies(name, device string, threshold float64, notify, policy string) (roomObject, roomObject, *apiError) {
	legacy, e := roomAlarmWithPolicy(name, device, threshold, notify)
	if e != nil {
		return nil, nil, e
	}
	d := legacy["definition"].(roomObject)
	alarm := d["alarm"].(roomObject)
	alarm["sources"] = []any{"event"}
	alarm["allowed_sources"] = []any{"automation"}
	// A stable per-project policy key separates unrelated policies; the rule ID
	// remains the true reference. Avoid creating an event intake on apply.
	pd := roomObject{"kind": "alarm_policy", "scope": "device", "mode": "single", "trigger": roomObject{"groups": nil, "for": "0s"}, "targets": roomObject{"max_targets": 200}, "freshness": roomObject{"max_age": "1m30s", "max_gap": "1m30s"}, "steps": nil, "alarm": alarm}
	for _, k := range []string{"trigger", "recovery"} {
		d[k].(roomObject)["for"] = "2s"
	}
	d["kind"] = "automation"
	delete(d, "alarm")
	d["freshness"] = roomObject{"max_age": "10m0s", "max_gap": "10m0s", "mode": "periodic"}
	d["steps"] = []any{roomObject{"kind": "alarm", "device_ref": "self", "alarm_policy_id": policy, "value": "qualified"}}
	budget := roomObject{"max_steps": 32, "max_depth": 3, "max_run_duration": "10m0s", "max_attempts": 5, "action_timeout": "30s"}
	pd["budget"] = budget
	d["budget"] = budget
	return roomObject{"name": name, "enabled": false, "definition": pd}, roomObject{"name": name + " 自动化", "enabled": false, "definition": d}, nil
}

// Select the new contract on only the explicit structured rejection; an
// unavailable validator or unrelated error must never trigger another write.
func roomEventRequired(c *client, name, device string, threshold float64, notify string) (bool, *apiError) {
	body, e := roomAlarmWithPolicy(name, device, threshold, notify)
	if e != nil {
		return false, e
	}
	res, e := c.call("POST", "/v1/rule-validation", nil, roomObject{"definition": body["definition"]}, "", newRequestID())
	if e != nil {
		return false, e
	}
	var v struct {
		Valid  *bool
		Issues []fieldError
	}
	if json.Unmarshal(res.body, &v) != nil || v.Valid == nil {
		return false, roomFail("无法确认告警校验结果")
	}
	if *v.Valid {
		return false, nil
	}
	if len(v.Issues) == 1 && v.Issues[0].Field == "alarm" && v.Issues[0].Code == "event_alarm_required" {
		return true, nil
	}
	return false, roomFail("告警校验失败，拒绝切换契约")
}

func roomEventMatches(r roomRuleSnapshot, body roomObject) bool {
	// Exact normalized JSON guards against broadened scope, foreign bindings in
	// definition, extra actions, and changed notifications. Normalize only the
	// nil/empty collections accepted by the server on the event policy.
	if r.Name != body["name"] {
		return false
	}
	raw, _ := json.Marshal(body["definition"])
	var want roomObject
	if json.Unmarshal(raw, &want) != nil {
		return false
	}
	got := r.Definition
	if want["kind"] == "alarm_policy" {
		for _, k := range []string{"steps"} {
			if xs, ok := got[k].([]any); ok && len(xs) == 0 {
				got = copyRoomMap(got)
				got[k] = nil
			}
		}
		if t, ok := got["trigger"].(roomObject); ok {
			if xs, ok := t["groups"].([]any); ok && len(xs) == 0 {
				got = copyRoomMap(got)
				t = copyRoomMap(t)
				t["groups"] = nil
				got["trigger"] = t
			}
		}
	}
	return reflect.DeepEqual(got, want)
}
func copyRoomMap(m roomObject) roomObject {
	o := roomObject{}
	for k, v := range m {
		o[k] = v
	}
	return o
}

func (j *roomJob) eventBodies(policy string) (roomObject, roomObject, *apiError) {
	p, l, e := roomEventBodies(j.spec.Name+" 高温", j.state.Device, j.spec.Threshold, j.state.NotifyPolicyID, policy)
	if e != nil {
		return nil, nil, e
	}
	p["definition"].(roomObject)["alarm"].(roomObject)["key"] = "room." + j.state.Digest[:32]
	return p, l, nil
}
func (j *roomJob) eventRule(core *client, id string, body roomObject) (roomRuleSnapshot, *apiError) {
	r, e := readRoomRule(core, id)
	if e != nil {
		return r, e
	}
	if !roomEventMatches(r, body) {
		return r, roomFail("事件告警定义已变更，停止操作")
	}
	ids, e := roomBindingIDs(core, id, j.state.Device)
	if e != nil {
		return r, e
	}
	if len(ids) > 0 {
		return r, roomFail("规则存在额外绑定")
	}
	return r, nil
}

// Require an independent exact server scope preview before enabling the link.
func (j *roomJob) previewEventLink(core *client, id string, body roomObject) *apiError {
	res, e := core.call("POST", "/v1/rules/"+id+"/change-preview", nil, roomObject{"definition": body["definition"]}, "", newRequestID())
	if e != nil {
		return e
	}
	var v struct {
		RuleID                string
		Token                 string
		Issues, BindingIssues []json.RawMessage
		Scope                 struct {
			DeviceIDs, TemplateIDs []string
			DeviceCount            int
			TemplateDeviceCount    *int
			Truncated              *bool
		}
	}
	if json.Unmarshal(res.body, &v) != nil || v.RuleID != id || v.Token == "" || len(v.Issues) != 0 || len(v.BindingIssues) != 0 || v.Scope.DeviceCount != 1 || len(v.Scope.DeviceIDs) != 1 || v.Scope.DeviceIDs[0] != j.state.Device || len(v.Scope.TemplateIDs) != 0 || v.Scope.TemplateDeviceCount == nil || *v.Scope.TemplateDeviceCount != 0 || v.Scope.Truncated == nil || *v.Scope.Truncated {
		return roomFail("自动化范围预览未确认单设备")
	}
	return nil
}

func (j *roomJob) createEventDraft(core *client, body roomObject, key string) (string, *apiError) {
	if e := roomAlarmCheck(core, body); e != nil {
		return "", e
	}
	body["request_id"] = key
	res, e := core.call("POST", "/v1/rules", nil, body, key, newRequestID())
	if e != nil {
		return "", e
	}
	var r struct{ ID string }
	if json.Unmarshal(res.body, &r) != nil || !roomID.MatchString(r.ID) {
		return "", &apiError{Code: "outcome_unknown", ExitCode: exitUnknownOutcome, Message: "未确认规则编号，保持原项目与幂等键"}
	}
	return r.ID, nil
}
func (j *roomJob) ensureEventDraft(core *client) *apiError {
	st := &j.state
	p, _, e := j.eventBodies(st.Alarm)
	if e != nil {
		return e
	}
	if st.Alarm == "" {
		if !j.apply {
			return roomFail("事件告警草稿未完成，请继续 apply")
		}
		id, e := j.createEventDraft(core, p, j.key("event-policy"))
		if e != nil {
			return e
		}
		st.Alarm = id
		if e = j.commit("event-policy.draft"); e != nil {
			return e
		}
	}
	r, e := j.eventRule(core, st.Alarm, p)
	if e != nil {
		return e
	}
	if st.PolicyEnabledVersion != 0 || st.EnabledVersion != 0 || *r.Enabled {
		return roomFail("项目包含已启用或未完成的事件告警，请先核对 arm/rollback")
	}
	if st.AlarmLink != "" {
		_, l, _ := j.eventBodies(st.Alarm)
		a, e := j.eventRule(core, st.AlarmLink, l)
		if e != nil {
			return e
		}
		if *a.Enabled {
			return roomFail("自动化已被外部启用")
		}
	}
	// This endpoint checks definition structure, not whether the target policy
	// is enabled. No link is written until arm has enabled the owned policy.
	_, l, _ := j.eventBodies(st.Alarm)
	return roomAlarmCheck(core, l)
}
func (j *roomJob) eventActive(core *client) *apiError {
	st := &j.state
	p, l, e := j.eventBodies(st.Alarm)
	if e != nil {
		return e
	}
	pr, e := j.eventRule(core, st.Alarm, p)
	if e != nil {
		return e
	}
	lr, e := j.eventRule(core, st.AlarmLink, l)
	if e != nil {
		return e
	}
	if !*pr.Enabled || !*lr.Enabled || pr.Version != st.PolicyEnabledVersion || lr.Version != st.EnabledVersion {
		return roomFail("告警或自动化不是本项目启用版本")
	}
	return nil
}
func (j *roomJob) eventToggle(core *client, r roomRuleSnapshot, b roomObject, enable bool, key string) (int, *apiError) {
	res, e := core.call("POST", "/v1/rules/"+r.ID+"/enabled", nil, roomObject{"version": r.Version, "enabled": enable}, key, newRequestID())
	// No ownership inference after an ambiguous enable. A disable can be
	// reconciled by exact version and definition readback.
	if enable {
		if e != nil {
			return 0, e
		}
		var ack roomRuleSnapshot
		if json.Unmarshal(res.body, &ack) != nil || ack.ID != r.ID || ack.Enabled == nil || !*ack.Enabled || ack.Version != r.Version+1 {
			return 0, &apiError{Code: "outcome_unknown", ExitCode: exitUnknownOutcome, Message: "启用结果未知，禁止重放或接管"}
		}
		return ack.Version, nil
	}
	rr, re := j.eventRule(core, r.ID, b)
	if re != nil {
		return 0, re
	}
	if *rr.Enabled || rr.Version != r.Version+1 {
		if e != nil {
			return 0, e
		}
		return 0, roomFail("停用结果未确认")
	}
	return rr.Version, nil
}
func (j *roomJob) armEvent(core *client) *apiError {
	st := &j.state
	if st.EnabledVersion != 0 {
		return j.eventActive(core)
	}
	if e := j.ensureEventDraft(core); e != nil {
		return e
	}
	if !j.confirm {
		j.stage = "arm-plan"
		j.changes = append(j.changes, "event-policy.enable", "threshold-link.create-disabled", "threshold-link.enable")
		return nil
	}
	if e := j.checkEventGroup(); e != nil {
		return e
	}
	p, l, e := j.eventBodies(st.Alarm)
	if e != nil {
		return e
	}
	pr, e := j.eventRule(core, st.Alarm, p)
	if e != nil {
		return e
	}
	if *pr.Enabled {
		return roomFail("不接管外部启用的告警")
	}
	j.stage = "arm-event-policy"
	// Record the exact successful activation receipt as soon as it arrives.
	version, e := j.eventToggle(core, pr, p, true, j.key(fmt.Sprintf("event-enable-%d", pr.Version)))
	if e != nil {
		return e
	}
	st.PolicyEnabledVersion = version
	compensate := func(cause *apiError) *apiError {
		if re := j.rollbackEvent(core, true); re != nil {
			j.stage = "rollback-required"
			return &apiError{Code: "rollback_required", ExitCode: exitUnknownOutcome, Message: "事件告警上线失败，无法确认完整停用", Hint: re.Code}
		}
		return &apiError{Code: "activation_rolled_back", ExitCode: exitError, Message: "事件告警上线失败，已核对停用", Hint: cause.Code}
	}
	if e = j.commit("event-policy.enabled"); e != nil {
		return compensate(e)
	}
	pr, e = j.eventRule(core, st.Alarm, p)
	if e != nil {
		return compensate(e)
	}
	if !*pr.Enabled || pr.Version != version {
		return compensate(roomFail("告警版本变化"))
	}
	if st.AlarmLink == "" {
		j.stage = "arm-link-draft"
		id, e := j.createEventDraft(core, l, j.key("event-link"))
		if e != nil {
			result := compensate(e)
			// A lost create response can leave a disabled draft whose ID is
			// unknown. The known policy has been stopped, but do not claim
			// that the unknown object was independently reconciled.
			if result.Code == "activation_rolled_back" && (e.ExitCode == exitUnknownOutcome || e.HTTPStatus >= 500) {
				return &apiError{Code: "outcome_unknown", ExitCode: exitUnknownOutcome, Message: "告警策略已停用；自动化草稿创建结果未知，请沿用原项目核对"}
			}
			return result
		}
		st.AlarmLink = id
		if e = j.commit("threshold-link.draft"); e != nil {
			return compensate(e)
		}
	}
	lr, e := j.eventRule(core, st.AlarmLink, l)
	if e != nil {
		return compensate(e)
	}
	if *lr.Enabled {
		return compensate(roomFail("自动化已被外部启用"))
	}
	if e = j.previewEventLink(core, st.AlarmLink, l); e != nil {
		return compensate(e)
	}
	if e = j.checkEventGroup(); e != nil {
		return compensate(e)
	}
	j.stage = "arm-link-enable"
	version, e = j.eventToggle(core, lr, l, true, j.key(fmt.Sprintf("link-enable-%d", lr.Version)))
	if e != nil {
		return compensate(e)
	}
	st.EnabledVersion = version
	if e = j.commit("threshold-link.enabled"); e != nil {
		return compensate(e)
	}
	if e = j.eventActive(core); e != nil {
		return compensate(e)
	}
	if e = j.checkEventGroup(); e != nil {
		return compensate(e)
	}
	if e = roomDashboardVerify(j.c, st.Dashboard, st.Device); e != nil {
		return compensate(e)
	}
	j.stage = "armed"
	return nil
}
func (j *roomJob) rollbackEvent(core *client, confirm bool) *apiError {
	st := &j.state
	j.stage = "rollback-check"
	if st.Alarm == "" {
		j.stage = "rollback-noop"
		return nil
	}
	p, l, e := j.eventBodies(st.Alarm)
	if e != nil {
		return e
	}
	// Read and verify both identities before doing anything. Do not disable a
	// policy while a link may be externally active; stop rather than take over.
	pr, e := j.eventRule(core, st.Alarm, p)
	if e != nil {
		return e
	}
	var lr roomRuleSnapshot
	if st.AlarmLink != "" {
		lr, e = j.eventRule(core, st.AlarmLink, l)
		if e != nil {
			return e
		}
	}
	owned := func(r roomRuleSnapshot, v int) bool {
		if r.ID == "" {
			return v == 0
		}
		if *r.Enabled {
			return v > 0 && r.Version == v
		}
		return v == 0 || r.Version == v+1
	}
	if !owned(pr, st.PolicyEnabledVersion) || !owned(lr, st.EnabledVersion) {
		return roomFail("不接管未确认归属或版本已变化的启用状态")
	}
	if st.EnabledVersion == 0 && st.PolicyEnabledVersion == 0 {
		j.stage = "rollback-noop"
		return nil
	}
	if !confirm {
		j.stage = "rollback-plan"
		j.changes = append(j.changes, "threshold-link.disable", "event-policy.disable")
		return nil
	}
	if st.EnabledVersion != 0 {
		if *lr.Enabled {
			if _, e = j.eventToggle(core, lr, l, false, j.key(fmt.Sprintf("link-disable-%d", lr.Version))); e != nil {
				return e
			}
		}
		st.EnabledVersion = 0
		if e = j.commit("threshold-link.disabled"); e != nil {
			return e
		}
	}
	if st.PolicyEnabledVersion != 0 {
		if *pr.Enabled {
			if _, e = j.eventToggle(core, pr, p, false, j.key(fmt.Sprintf("event-disable-%d", pr.Version))); e != nil {
				return e
			}
		}
		st.PolicyEnabledVersion = 0
		if e = j.commit("event-policy.disabled"); e != nil {
			return e
		}
	}
	j.stage = "rolled-back"
	return nil
}
