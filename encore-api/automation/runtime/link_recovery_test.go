package runtime

import (
	"encore.app/automation/domain"
	"testing"
)

func TestLinkRecoveryProgram(t *testing.T) {
	threshold := func(op, value string) domain.Trigger {
		return domain.Trigger{Groups: []domain.Group{{Conditions: []domain.Condition{{Source: "self", Signal: domain.SignalTelemetry, Key: "water", Operator: op, Value: value}}}}}
	}
	rec := threshold("<=", "5")
	d := domain.Definition{Kind: domain.KindAutomation, Trigger: threshold(">", "6"), Recovery: &rec, Steps: []domain.Step{{Kind: domain.StepNotify}, {Kind: domain.StepAlarm, AlarmPolicyID: "major", DeviceRef: "target"}, {Kind: domain.StepAction}}}
	p := linkProgram(d, []byte(`{"link_edge":"clear"}`))
	if len(p) != 1 || p[0].Step.Kind != domain.StepAlarm || p[0].Step.AlarmPolicyID != "major" || p[0].Step.DeviceRef != "target" || p[0].Step.Value != "clear" {
		t.Fatal(p)
	}
	for _, s := range []string{`{}`, `{"link_edge":"qualified"}`} {
		if p := linkProgram(d, []byte(s)); len(p) != 3 || p[1].Step.Value != "" {
			t.Fatal(p)
		}
	}
	rec.Groups[0].Conditions[0].Key = "other"
	if _, ok := linkedAlarm(d); ok {
		t.Fatal("mismatched signal")
	}
	d.Recovery = nil
	if _, ok := linkedAlarm(d); ok {
		t.Fatal("legacy rule")
	}
}
