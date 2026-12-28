package automation

import (
	"encore.app/automation/domain"
	"encore.app/automation/runtime"
	"testing"
	"time"
)

func TestEachStepActsOnTheDeviceItNames(t *testing.T) {
	e := newEnv(t)
	def := domain.Definition{
		Kind:  domain.KindScene,
		Mode:  domain.ModeSingle,
		Scope: domain.ScopeRule,
		Freshness: domain.Freshness{
			MaxAge: domain.Duration(10 * time.Minute),
			MaxGap: domain.Duration(10 * time.Minute),
		},
		Targets: domain.TargetSpec{DeviceIDs: []string{e.dev1, e.dev2}},
		Steps: []domain.Step{
			{Kind: domain.StepAction, DeviceRef: e.dev1, Action: "attribute",
				Identifier: "switch", Value: "1"},
			{Kind: domain.StepAction, DeviceRef: e.dev2, Action: "attribute",
				Identifier: "speed", Value: "2"},
		},
	}
	def.Normalize()
	rule := e.createRule(def)

	before := e.cmds.count()
	run, err := e.rt.RunNow(e.ctx(), rule, "")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if run.Status != runtime.StatusSucceeded {
		t.Fatalf("want succeeded, got %q (%s / %s)", run.Status, run.ReasonCode, run.Reason)
	}

	calls := e.cmds.calls[before:]
	if len(calls) != 2 {
		t.Fatalf("want one command per step, got %d: %+v", len(calls), calls)
	}
	if calls[0].DeviceID != e.dev1 || calls[0].Identifier != "switch" {
		t.Fatalf("step 0 must act on %s/switch, got %+v", e.dev1, calls[0])
	}
	if calls[1].DeviceID != e.dev2 || calls[1].Identifier != "speed" {
		t.Fatalf("step 1 must act on %s/speed, got %+v", e.dev2, calls[1])
	}
}

// TestAStepNamingAForeignDeviceStops: a step whose device is not in the run's
// target set must fail rather than fall back to the remaining targets, because
// falling back would command devices the author did not name.
func TestAStepNamingAForeignDeviceStops(t *testing.T) {
	e := newEnv(t)
	def := domain.Definition{
		Kind:  domain.KindScene,
		Mode:  domain.ModeSingle,
		Scope: domain.ScopeRule,
		Freshness: domain.Freshness{
			MaxAge: domain.Duration(10 * time.Minute),
			MaxGap: domain.Duration(10 * time.Minute),
		},
		Targets: domain.TargetSpec{DeviceIDs: []string{e.dev1}},
		Steps: []domain.Step{
			{Kind: domain.StepAction, DeviceRef: "device-that-is-not-a-target",
				Action: "attribute", Identifier: "switch", Value: "1"},
		},
	}
	def.Normalize()
	rule := e.createRule(def)

	before := e.cmds.count()
	run, err := e.rt.RunNow(e.ctx(), rule, "")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if got := e.cmds.count() - before; got != 0 {
		t.Fatalf("no command may be sent when the step names a foreign device, got %d", got)
	}
	if run.Status != runtime.StatusFailed {
		t.Fatalf("want failed, got %q", run.Status)
	}
	if got := e.stepStatuses(run.ID); len(got) != 1 || got[0] != "0:action:failed" {
		t.Fatalf("want the step to fail: %v", got)
	}
}
