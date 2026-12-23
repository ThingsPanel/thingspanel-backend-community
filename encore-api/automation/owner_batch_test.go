package automation

import (
	"encore.app/automation/domain"
	"encore.app/automation/store"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"testing"
)

func TestOwnerBatchRoutesTriggerAndRecovery(t *testing.T) {
	event := []store.IngestEvent{{Signal: domain.SignalTelemetry, DeviceID: "d1", Key: "heat"}}
	tr := domain.Trigger{Groups: []domain.Group{{Conditions: []domain.Condition{{Signal: domain.SignalTelemetry, Source: "device", DeviceID: "d1", Key: "heat"}}}}}
	for _, d := range []domain.Definition{{Trigger: tr}, {Recovery: &tr}, {Trigger: tr, TriggerScope: &domain.TriggerScope{DeviceConfigIDs: []string{"template"}}}} {
		if !needsEvaluation([]domain.Definition{d}, event) {
			t.Fatal("eligible signal bypassed evaluator")
		}
	}
	event[0].DeviceID = "other"
	if needsEvaluation([]domain.Definition{{Trigger: tr}}, event) {
		t.Fatal("unrelated subject matched")
	}
	tr.Groups[0].Conditions[0].Source = "self"
	if !needsEvaluation([]domain.Definition{{Trigger: tr}}, event) {
		t.Fatal("self signal skipped")
	}
}

func TestDeviceProjectionBarrier(t *testing.T) {
	var packets [][]store.IngestEvent
	for i := 0; i < 256; i++ {
		packets = append(packets, []store.IngestEvent{{DeviceID: fmt.Sprint(i % 16), EventID: fmt.Sprint(i)}})
	}
	var mu sync.Mutex
	seen := map[string]int{}
	owners := map[string]int{}
	calls := 0
	errSentinel := errors.New("one partition failed")
	err := projectByDevice(packets, func(group [][]store.IngestEvent) error {
		mu.Lock()
		defer mu.Unlock()
		calls++
		for _, p := range group {
			e := p[0]
			if prev := owners[e.DeviceID]; prev != 0 && prev != calls {
				t.Errorf("device split: %s", e.DeviceID)
			}
			owners[e.DeviceID] = calls
			n, _ := strconv.Atoi(e.DeviceID)
			if e.EventID != fmt.Sprint(n+16*seen[e.DeviceID]) {
				t.Error("reordered")
			}
			seen[e.DeviceID]++
		}
		if calls == 1 {
			return errSentinel
		}
		return nil
	})
	if !errors.Is(err, errSentinel) || calls != 4 || len(seen) != 16 {
		t.Fatalf("barrier: %v %d %d", err, calls, len(seen))
	}
	for _, n := range seen {
		if n != 16 {
			t.Fatalf("missing: %d", n)
		}
	}
}

func TestSubscribedProjectionCrossDeviceRecovery(t *testing.T) {
	tr := domain.Trigger{Groups: []domain.Group{{Conditions: []domain.Condition{{Signal: domain.SignalTelemetry, Source: "device", DeviceID: "other", Key: "heat"}}}}}
	defs := []domain.Definition{{Recovery: &tr}}
	events := []store.IngestEvent{{DeviceID: "other", Signal: domain.SignalTelemetry, Key: "humidity"}, {DeviceID: "other", Signal: domain.SignalTelemetry, Key: "heat"}}
	if !referencesSignal(defs, events) || referencesSignal(defs, events[:1]) {
		t.Fatal("recovery projection mismatch")
	}
	tr.Groups[0].Conditions[0].Source = "self"
	events[1].DeviceID = "different"
	if !referencesSignal(defs, events) {
		t.Fatal("self subscription lost")
	}
}

func TestIndependentAlarmGate(t *testing.T) {
	d := domain.Definition{Kind: domain.KindAutomation, Scope: domain.ScopeDevice, Mode: domain.ModeParallel, Trigger: domain.Trigger{Groups: []domain.Group{{Conditions: []domain.Condition{{Source: "device", DeviceID: "a", Signal: domain.SignalTelemetry}}}}}, Steps: []domain.Step{{Kind: domain.StepAlarm, DeviceRef: "a"}}}
	if !independentAlarms([]domain.Definition{d}) {
		t.Fatal("simple rule rejected")
	}
	d.Steps[0].Guard = &domain.Group{}
	if independentAlarms([]domain.Definition{d}) {
		t.Fatal("guard bypassed")
	}
	d.Steps[0].Guard = nil
	d.Steps[0].DeviceRef = "b"
	if independentAlarms([]domain.Definition{d}) {
		t.Fatal("cross device bypassed")
	}
}

func TestAlarmMissIndex(t *testing.T) {
	rule := func(op, value string) domain.Definition {
		return domain.Definition{Kind: domain.KindAutomation, Trigger: domain.Trigger{Groups: []domain.Group{{Conditions: []domain.Condition{{DeviceID: "a", Source: "device", Signal: domain.SignalTelemetry, Key: "k", Operator: op, Value: value}}}}}}
	}
	idx := indexAlarms([]domain.Definition{rule(">", "30"), rule("=", "2.0")})
	e := store.IngestEvent{DeviceID: "a", Signal: domain.SignalTelemetry, Quality: domain.QualityGood, Key: "k", Value: 3.0}
	if !idx.falseInput(e) {
		t.Fatal("clear miss not batched")
	}
	if m, n := idx.split([][]store.IngestEvent{{e}, {e}}); len(m) != 0 || len(n) != 2 {
		t.Fatal("device order lost")
	}
	for _, v := range []any{2.0, 31.0, "not-a-number"} {
		e.Value = v
		if idx.falseInput(e) {
			t.Fatalf("unexpected miss %v", v)
		}
	}
}

func TestSubscribedOnlyDefaults(t *testing.T) {
	for value, want := range map[string]bool{"": true, "1": true, "0": false, "false": false} {
		t.Setenv("TP_AUTOMATION_SUBSCRIBED_ONLY", value)
		if subscribedOnlyEnabled() != want {
			t.Errorf("unexpected mode for %q", value)
		}
	}
}
