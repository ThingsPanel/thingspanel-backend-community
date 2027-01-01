package main

import (
	"encoding/json"
	"fmt"
	"time"
)

type roomRuleSnapshot struct {
	ID, Name   string
	Enabled    *bool
	Version    int
	Definition map[string]any
}

// All automation helpers take a client rooted at /automation-core.
func readRoomRule(c *client, id string) (roomRuleSnapshot, *apiError) {
	var r roomRuleSnapshot
	if !roomID.MatchString(id) {
		return r, roomFail("无效的告警规则 ID")
	}
	res, e := c.call("GET", "/v1/rules/"+id, nil, nil, "", newRequestID())
	if e != nil {
		return r, e
	}
	if json.Unmarshal(res.body, &r) != nil || r.ID != id || r.Enabled == nil || r.Version < 1 {
		return r, roomFail("无法确认规则 ID、启用状态及版本")
	}
	return r, nil
}

func roomRuleStatus(c *client, id string) (bool, int, *apiError) {
	r, e := readRoomRule(c, id)
	if e != nil {
		return false, 0, e
	}
	return *r.Enabled, r.Version, nil
}

func roomBindingIDs(c *client, ruleID, deviceID string) ([]string, *apiError) {
	if !roomID.MatchString(ruleID) || !roomID.MatchString(deviceID) {
		return nil, roomFail("无效的规则或设备 ID")
	}
	res, e := c.call("GET", "/v1/rules/"+ruleID+"/bindings", nil, nil, "", newRequestID())
	if e != nil {
		return nil, e
	}
	var data struct {
		Bindings []struct {
			ID, Source string
			RuleID     string `json:"rule_id"`
			DeviceID   string `json:"device_id"`
			Template   string `json:"device_config_id"`
			Enabled    *bool
			Detached   *time.Time `json:"detached_at"`
		}
		Note string
	}
	// Encore returns null plus a note when there have never been any bindings.
	if json.Unmarshal(res.body, &data) != nil || (data.Bindings == nil && data.Note == "") {
		return nil, roomFail("无法确认规则绑定列表")
	}
	var ids []string
	for _, b := range data.Bindings {
		if b.RuleID != ruleID || !roomID.MatchString(b.ID) || b.Enabled == nil {
			return nil, roomFail("绑定信息不完整")
		}
		if !*b.Enabled && b.Detached != nil {
			continue
		}
		if !*b.Enabled || b.Detached != nil || b.Source != "device" || b.DeviceID != deviceID || b.Template != "" {
			return nil, roomFail("存在项目外绑定或绑定状态异常，禁止操作")
		}
		ids = append(ids, b.ID)
	}
	return ids, nil
}

func (j *roomJob) rollbackRule(core *client) (roomRuleSnapshot, *apiError) {
	st := j.state
	r, e := readRoomRule(core, st.Alarm)
	if e != nil {
		return r, e
	}
	if r.Name != j.spec.Name+" 高温" || !roomAlarmDefinitionMatches(r.Definition, st.Device, j.spec.Threshold, st.NotifyPolicyID) {
		return r, roomFail("规则名称、目标、条件或通知组与项目不符，停止回滚")
	}
	ids, e := roomBindingIDs(core, st.Alarm, st.Device)
	if e != nil {
		return r, e
	}
	if len(ids) > 0 {
		return r, roomFail("单设备规则出现额外绑定，停止回滚")
	}
	return r, nil
}

// Rollback only compensates activation. Preserve the disabled rule, telemetry,
// monitoring resources and notification history. Never detach foreign bindings.
func (j *roomJob) rollback(confirm bool) *apiError {
	j.stage = "rollback-check"
	st := &j.state
	core := *j.c
	core.baseURL += "/automation-core"
	if st.AlarmMode == roomEventMode {
		return j.rollbackEvent(&core, confirm)
	}
	if st.EnabledVersion == 0 && st.Alarm == "" {
		j.stage = "rollback-noop"
		return nil
	}
	r, e := j.rollbackRule(&core)
	if e != nil {
		return e
	}
	if *r.Enabled {
		if st.EnabledVersion <= 0 || r.Version != st.EnabledVersion {
			return &apiError{Code: "version_conflict", ExitCode: exitConflict, Message: "规则并非本次项目启用或版本已变，停止回滚"}
		}
		if !confirm {
			j.stage = "rollback-plan"
			j.changes = append(j.changes, "alarm.disable")
			return nil
		}
		j.stage = "rollback-disable"
		key := j.key(fmt.Sprintf("disable-%d", r.Version))
		_, writeErr := core.call("POST", "/v1/rules/"+st.Alarm+"/enabled", nil, roomObject{"version": r.Version, "enabled": false}, key, newRequestID())
		// Resolve lost responses by reading the postcondition. Never retry a write.
		r, e = j.rollbackRule(&core)
		if writeErr != nil && (e != nil || *r.Enabled) {
			return writeErr
		}
		if e != nil {
			return e
		}
	}
	if *r.Enabled {
		return roomFail("回读仍为启用，未确认回滚")
	}
	if st.EnabledVersion == 0 {
		j.stage = "rollback-noop"
		return nil
	}
	if r.Version != st.EnabledVersion+1 {
		return roomFail("规则已停用但版本与预期不符，请先核实变更记录")
	}
	if !confirm {
		j.stage = "rollback-plan"
		j.changes = append(j.changes, "alarm.record-disabled")
		return nil
	}
	j.stage = "rollback-save"
	st.EnabledVersion = 0
	j.changes = append(j.changes, "alarm.disabled")
	if e = j.save(); e != nil {
		return e
	}
	j.stage = "rolled-back"
	return nil
}
