package runtime

import (
	"encoding/json"
	"encore.app/automation/domain"
	"encore.app/automation/ports"
	"encore.app/automation/store"
	"strings"
	"testing"
	"time"
)

func TestAlarmMail(t *testing.T) {
	at := time.Date(2026, 12, 19, 1, 2, 3, 0, time.UTC)
	ep := &store.Episode{SubjectID: "station", Level: "H"}
	meta := ports.AlarmMetadata{DeviceName: "二号站", TemplateName: "水文站模板", Measurements: map[string]ports.Measurement{"level": {Name: "水位", Unit: "m"}}}
	for _, tc := range []struct{ kind, action, op, value, actual string }{{TransitionQualified, "触发", ">", "8", "9.5"}, {TransitionClear, "恢复", "<=", "7", "0"}} {
		tr := domain.Trigger{Groups: []domain.Group{{Conditions: []domain.Condition{{Key: "level", Signal: domain.SignalTelemetry, Operator: tc.op, Value: tc.value}}}}}
		rule := &store.Rule{Name: "水位预警"}
		if tc.kind == TransitionClear {
			rule.Definition.Recovery = &tr
		} else {
			rule.Definition.Trigger = tr
		}
		reasons := []domain.Reason{{Code: "condition_met", Key: "level", DeviceID: "station", Expected: tc.op + " " + tc.value, Actual: tc.actual}}
		in := decisionInput{res: domain.Result{Reasons: reasons}, c: cause{ObservedAt: at}}
		for _, scene := range []bool{false, true} {
			if scene {
				raw, _ := json.Marshal(observation("重大联动", reasons, "station", tr, at))
				in = decisionInput{}
				if err := json.Unmarshal(raw, &in.c.Scene); err != nil {
					t.Fatal(err)
				}
			}
			title, body := alarmMail(rule, ep, tc.kind, in, meta, time.Time{})
			if title != "设备告警"+tc.action || scene && !strings.Contains(body, "重大联动") {
				t.Fatal(title, body)
			}
			for _, s := range []string{"告警" + tc.action + "：水位预警", "二号站", "水文站模板", "实测水位：" + tc.actual + " m", "条件：水位 " + tc.op + " " + tc.value + " m", "高（H）", "2026-12-19 09:02:03 +08:00"} {
				if !strings.Contains(body, s) {
					t.Fatal(s, body)
				}
			}
		}
		if observation("", reasons, "other", tr, at) != nil {
			t.Fatal("other device")
		}
		_, body := alarmMail(rule, ep, tc.kind, decisionInput{}, ports.AlarmMetadata{}, at)
		if strings.Contains(body, "实测") || strings.Contains(body, "模板") || !strings.Contains(body, "station") {
			t.Fatal(body)
		}
	}
}
