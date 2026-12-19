package store

import (
	"encore.app/automation/domain"
	"testing"
	"time"
)

func TestHistoricalBindingHint(t *testing.T) {
	ep := &Episode{TenantID: "a", SubjectID: "d", PolicyID: "r"}
	tr := &Transition{CreatedAt: time.Now()}
	rule := &Rule{Definition: domain.Definition{TriggerScope: &domain.TriggerScope{DeviceConfigIDs: []string{"c"}}}}
	b := &Binding{TenantID: "a", RuleID: "r", DeviceConfigID: "c", Enabled: true, Source: "template"}
	check := func(want string) {
		t.Helper()
		if got := historicalBindingHint([]*Binding{b}, ep, tr, rule); got != want {
			t.Fatalf("got %q want %q", got, want)
		}
	}
	check("template")
	b.DeviceConfigID = "other"
	check("")
	b.DeviceConfigID = ""
	b.DeviceID = "d"
	b.Source = "device"
	check("")
	rule.Definition.TriggerScope = &domain.TriggerScope{DeviceIDs: []string{"d"}}
	check("device")
	b.UpdatedAt = tr.CreatedAt.Add(time.Second)
	check("")
	b.UpdatedAt = time.Time{}
	b.TenantID = "b"
	check("")
}
