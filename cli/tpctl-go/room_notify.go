package main

import (
	"encoding/json"
	"net/url"
	"time"
)

// These are source transitions, never proof of provider acceptance or delivery.
type roomNotificationEvent struct {
	Reason    string       `json:"notificationReason,omitempty"`
	EventID   string       `json:"sourceEventId,omitempty"`
	Receipt   *roomReceipt `json:"receipt,omitempty"`
	ID        string       `json:"id"`
	RuleID    string       `json:"ruleId"`
	DeviceID  string       `json:"deviceId"`
	EpisodeID string       `json:"episodeId"`
	Kind      string       `json:"kind"`
	CreatedAt time.Time    `json:"createdAt"`
}

// Only report a complete transition pair for a single alarm episode. A device
// with the same telemetry keys must not be mistaken for the monitored device.
func roomNotificationEvents(c *client, ruleID, deviceID, episodeID string) ([]roomNotificationEvent, *apiError) {
	if !roomID.MatchString(ruleID) || !roomID.MatchString(deviceID) || !roomID.MatchString(episodeID) {
		return nil, roomFail("缺少合法的规则、设备或告警编号")
	}
	path := "/v1/alarms/" + episodeID
	r, e := c.call("GET", path, nil, nil, "", newRequestID())
	if e != nil {
		return nil, e
	}
	var alarm struct {
		ID, State string
		Policy    string `json:"policy_id"`
		Subject   string `json:"subject_id"`
	}
	if json.Unmarshal(r.body, &alarm) != nil || alarm.ID != episodeID || alarm.Policy != ruleID || alarm.Subject != deviceID || alarm.State != "cleared" {
		return nil, roomFail("告警范围不匹配或尚未恢复")
	}
	r, e = c.call("GET", path+"/transitions", nil, nil, "", newRequestID())
	if e != nil {
		return nil, e
	}
	var list struct {
		Transitions []struct {
			ID, Kind, Evidence string
			Seq                int64
			At                 time.Time `json:"created_at"`
		}
	}
	if json.Unmarshal(r.body, &list) != nil {
		return nil, roomFail("无法读取告警状态历史")
	}
	var pair []roomNotificationEvent
	var seq int64
	for _, row := range list.Transitions {
		if row.Kind != "qualified" && row.Kind != "clear" {
			continue
		}
		var ev struct {
			Notification struct{ DeviceID, RuleID, Reason, EventID, ActionID string }
		}
		if !roomID.MatchString(row.ID) || row.At.IsZero() || row.Seq <= seq || json.Unmarshal([]byte(row.Evidence), &ev) != nil || ev.Notification.DeviceID != deviceID || ev.Notification.RuleID != ruleID {
			return nil, roomFail("转换记录与设备或规则不一致")
		}
		n := ev.Notification
		if n.Reason == "queued" && (!roomID.MatchString(n.EventID) || n.ActionID != "alarm:"+row.ID+":notify") {
			return nil, roomFail("通知事件与告警动作不匹配")
		}
		pair = append(pair, roomNotificationEvent{ID: row.ID, RuleID: ruleID, DeviceID: deviceID, EpisodeID: episodeID, Kind: row.Kind, CreatedAt: row.At, Reason: n.Reason, EventID: n.EventID})
		seq = row.Seq
	}
	if len(pair) != 2 || pair[0].Kind != "qualified" || pair[1].Kind != "clear" || pair[0].ID == pair[1].ID || pair[1].CreatedAt.Before(pair[0].CreatedAt) {
		return nil, roomFail("需要同一告警唯一的触发与恢复记录")
	}
	return pair, nil
}

// Keep contact addresses and provider payloads outside AI tool output.
type roomReceipt struct {
	SourceEventID  string `json:"sourceEventId"`
	ActionID       string `json:"actionId"`
	IntakeStatus   string `json:"intakeStatus"`
	BlockedReason  string `json:"blockedReason,omitempty"`
	PolicyID       string `json:"policyId,omitempty"`
	PolicyRevision int    `json:"policyRevision,omitempty"`
	Deliveries     []struct {
		Simulated bool   `json:"simulated"`
		Dispatch  string `json:"dispatchStatus"`
		Delivery  string `json:"deliveryStatus"`
		Attempts  int    `json:"attemptCount"`
	} `json:"deliveries"`
}

func (ev *roomNotificationEvent) resolveReceipt(c *client) *apiError {
	if ev.Reason != "queued" {
		return nil
	}
	q := url.Values{"sourceId": {ev.EventID}, "page": {"1"}, "pageSize": {"2"}}
	res, e := c.call("GET", "/api/v2/notifications", q, nil, "", newRequestID())
	if e != nil {
		return e
	}
	var v struct {
		Code int
		Data struct {
			Items []roomReceipt
			Total *int
		}
	}
	if json.Unmarshal(res.body, &v) != nil || v.Code != 200 || v.Data.Total == nil || *v.Data.Total != len(v.Data.Items) || len(v.Data.Items) > 1 {
		return roomFail("无法唯一定位通知请求")
	}
	if len(v.Data.Items) == 0 {
		return nil
	}
	r := v.Data.Items[0]
	if r.SourceEventID != ev.EventID || r.ActionID != "alarm:"+ev.ID+":notify" || r.IntakeStatus == "" {
		return roomFail("通知回执与本次触发或恢复不符")
	}
	ev.Receipt = &r
	return nil
}
