package runtime

import (
	"encore.app/automation/store"
	"testing"
)

func TestSingleAlarmTarget(t *testing.T) {
	for _, tc := range []struct {
		targets    []store.Target
		id, reason string
	}{
		{nil, "", "missing_subject"},
		{[]store.Target{{DeviceID: "a"}}, "", "missing_subject"},
		{[]store.Target{{DeviceID: "a"}, {DeviceID: "b", Selected: true, Status: "succeeded"}}, "b", ""},
		{[]store.Target{{DeviceID: "a", Selected: true}, {DeviceID: "b", Selected: true}}, "", "ambiguous_alarm_subject"},
	} {
		id, reason := singleAlarmTarget(tc.targets)
		if id != tc.id || reason != tc.reason {
			t.Errorf("targets %v resolved to %q, %q", tc.targets, id, reason)
		}
	}
}
