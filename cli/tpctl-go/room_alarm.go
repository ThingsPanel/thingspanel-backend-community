package main

import (
	"encoding/json"
	"math"
	"reflect"
	"regexp"
	"strconv"
	"strings"
)

var roomAlarmID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

func roomAlarmError(message string) *apiError {
	return &apiError{Code: "failed_precondition", Message: message, ExitCode: exitInvalid}
}

// A self condition can match unrelated devices reporting the same key.
// Pin BOTH conditions and the target. This is a disabled draft, never a
// subscription: live evaluation also needs a separately audited binding.
func roomAlarm(name, deviceID string, threshold float64) (map[string]any, *apiError) {
	if strings.TrimSpace(name) == "" || !roomAlarmID.MatchString(deviceID) || math.IsNaN(threshold) || math.IsInf(threshold, 0) {
		return nil, roomAlarmError("机房告警需要名称、单个设备 ID 和有效温度阈值")
	}
	condition := func(op string) map[string]any {
		c := map[string]any{"source": "device", "device_id": deviceID, "signal": "telemetry", "key": "temperature", "operator": op, "value": strconv.FormatFloat(threshold, 'f', -1, 64), "unit": "℃"}
		return map[string]any{"groups": []any{map[string]any{"conditions": []any{c}}}}
	}
	return map[string]any{"name": name, "enabled": false, "definition": map[string]any{
		"kind": "alarm_policy", "scope": "device", "mode": "single", "trigger": condition(">"), "recovery": condition("<="),
		"targets":   map[string]any{"device_ids": []any{deviceID}, "max_targets": 1},
		"freshness": map[string]any{"max_age": "10m", "max_gap": "10m"},
		"alarm":     map[string]any{"sources": []string{"detector"}, "level": "H"}, "steps": []any{},
	}}, nil
}

func roomAlarmValidate(c *client, name, deviceID string, threshold float64) *apiError {
	body, e := roomAlarm(name, deviceID, threshold)
	if e != nil {
		return e
	}
	return roomAlarmCheck(c, body)
}

func roomAlarmCheck(c *client, body map[string]any) *apiError {
	resp, e := c.call("POST", "/v1/rule-validation", nil, map[string]any{"definition": body["definition"]}, "", newRequestID())
	if e != nil {
		return e
	}
	var v struct{ Valid bool }
	if json.Unmarshal(resp.body, &v) != nil || !v.Valid {
		return roomAlarmError("服务端未通过机房高温告警校验")
	}
	return nil
}

func roomAlarmEnsure(c *client, name, deviceID string, threshold float64, key, existingID string) (string, *apiError) {
	body, e := roomAlarm(name, deviceID, threshold)
	if e != nil {
		return "", e
	}
	id := existingID
	if id == "" {
		if !validNativeIdempotencyKey(key) {
			return "", roomAlarmError("创建告警草稿需要有效幂等键")
		}
		if e := roomAlarmCheck(c, body); e != nil {
			return "", e
		}
		body["request_id"] = key
		resp, e := c.call("POST", "/v1/rules", nil, body, key, newRequestID())
		if e != nil {
			return "", e
		}
		var created struct{ ID string }
		if json.Unmarshal(resp.body, &created) != nil || !roomAlarmID.MatchString(created.ID) {
			return "", &apiError{Code: "outcome_unknown", ExitCode: exitUnknownOutcome, Message: "未收到有效规则 ID，请先核对告警草稿"}
		}
		id = created.ID
	}
	if !roomAlarmID.MatchString(id) {
		return "", roomAlarmError("规则 ID 无效")
	}
	path := "/v1/rules/" + id
	resp, e := c.call("GET", path, nil, nil, "", newRequestID())
	if e != nil {
		return id, e
	}
	var rule struct {
		ID, Name   string
		Enabled    *bool
		Definition map[string]any
	}
	if json.Unmarshal(resp.body, &rule) != nil || rule.ID != id || rule.Name != name || rule.Enabled == nil || *rule.Enabled || !roomAlarmMatches(rule.Definition, body["definition"].(map[string]any)) {
		return id, roomAlarmError("告警草稿未能确认禁用、设备范围或阈值，请核实规则 " + id)
	}
	preview, e := c.call("POST", path+"/change-preview", nil, map[string]any{"definition": body["definition"]}, "", newRequestID())
	if e != nil {
		return id, e
	}
	var p struct {
		RuleID string
		Scope  struct {
			DeviceIDs, TemplateIDs []string
			DeviceCount            int
			TemplateDeviceCount    *int
			Truncated              *bool
		}
	}
	s := &p.Scope
	if json.Unmarshal(preview.body, &p) != nil || p.RuleID != id || s.Truncated == nil || *s.Truncated || s.DeviceCount != 1 || len(s.DeviceIDs) != 1 || s.DeviceIDs[0] != deviceID || len(s.TemplateIDs) != 0 || s.TemplateDeviceCount == nil || *s.TemplateDeviceCount != 0 {
		return id, roomAlarmError("告警预览未能确认仅覆盖指定设备")
	}
	return id, nil
}

func roomAlarmMatches(got, want map[string]any) bool {
	for _, k := range []string{"kind", "mode", "scope"} {
		if got[k] != want[k] {
			return false
		}
	}
	targets, _ := got["targets"].(map[string]any)
	if len(targets) != 2 || targets["max_targets"] != float64(1) || !reflect.DeepEqual(targets["device_ids"], want["targets"].(map[string]any)["device_ids"]) {
		return false
	}
	for _, k := range []string{"trigger", "recovery"} {
		t, _ := got[k].(map[string]any)
		if !reflect.DeepEqual(t["groups"], want[k].(map[string]any)["groups"]) {
			return false
		}
	}
	alarm, _ := got["alarm"].(map[string]any)
	if alarm["level"] != "H" || !reflect.DeepEqual(alarm["sources"], []any{"detector"}) {
		return false
	}
	steps, ok := got["steps"].([]any)
	return ok && len(steps) == 0
}
