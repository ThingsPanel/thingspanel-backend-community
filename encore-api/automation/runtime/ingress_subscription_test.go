package runtime

import (
	"encore.app/automation/domain"
	"encore.app/automation/store"
	"testing"
)

func TestBindingOnlyWakesOnSubscribedInput(t *testing.T) {
	trigger := domain.Trigger{Groups: []domain.Group{{Conditions: []domain.Condition{
		{Source: "self", Signal: domain.SignalTelemetry, Key: "level"},
		{Source: "device", DeviceID: "a", Signal: domain.SignalAlarm, Key: "qualified"},
	}}}}
	for _, tc := range []struct {
		signal  domain.SignalKind
		key, id string
		want    bool
	}{
		{domain.SignalTelemetry, "level", "b", true}, {domain.SignalTelemetry, "other", "b", false},
		{domain.SignalAlarm, "level", "b", false}, {domain.SignalAlarm, "qualified", "b", false},
		{domain.SignalAlarm, "qualified", "a", true},
	} {
		if subscribesTo(trigger, &store.IngestEvent{Signal: tc.signal, Key: tc.key, DeviceID: tc.id}) != tc.want {
			t.Errorf("unexpected subscription: %+v", tc)
		}
	}
}
