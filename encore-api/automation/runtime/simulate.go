package runtime

import (
	"context"
	"encore.app/automation/domain"
	"time"

	"github.com/ThingsPanel/thingspanel-common-components/pkg/sceneautomation/rules"
)

type SimSample = rules.SimSample
type SimStep = rules.SimStep
type SimAction = rules.SimAction
type SimResult = rules.SimResult

// Simulate replays samples against the same evaluator the runtime uses, with a
// virtual clock and an in-memory state map. It never calls a command, an alarm
// or the notification core, so SideEffects is always zero.
func (r *Runtime) Simulate(ctx context.Context, tenantID, ruleID string, samples []SimSample) (*SimResult, error) {
	rule, err := r.store.GetRule(ctx, tenantID, ruleID)
	if err != nil {
		return nil, err
	}

	run := rules.Simulation[domain.TimeWindow]{
		ID: rule.ID, Revision: rule.Revision, DefinitionHash: rule.DefinitionHash, HasParams: rule.Definition.HasParams(),
		Fresh:        func(s domain.Sample, at time.Time, f domain.Freshness) bool { return checkFreshness(s, at, f).OK },
		Scope:        func(device string) *domain.Result { return r.TriggerScopeResult(ctx, rule, device) },
		SelfTemplate: func(device string) func() (string, error) { return r.selfTemplateLookup(ctx, tenantID, device) },
		Bind: func(device string) (rules.SimulationProgram[domain.TimeWindow], error) {
			bound, err := bindRule(rule, r.bindingsFor(ctx, tenantID, device)[rule.ID])
			if err != nil {
				return rules.SimulationProgram[domain.TimeWindow]{}, err
			}
			def := bound.Definition
			program := rules.SimulationProgram[domain.TimeWindow]{
				Kind: def.Kind, Trigger: def.Trigger, Recovery: def.Recovery, Freshness: def.Freshness, Budget: def.Budget,
			}
			for _, ins := range Compile(def.Steps) {
				step := ins.Step
				program.Instructions = append(program.Instructions, rules.SimulationInstruction[domain.TimeWindow]{
					Jump: ins.Op == OpJump, JumpTarget: ins.JumpTarget, ElseTarget: ins.ElseTarget, Path: ins.Path,
					Step: rules.StepFields[domain.TimeWindow, struct{}]{
						Kind: step.Kind, Action: step.Action, Identifier: step.Identifier, Value: step.Value, Wait: step.Wait,
						AlarmPolicyID: step.AlarmPolicyID, NotificationPolicyID: step.NotificationPolicyID,
						Condition: step.Condition, Guard: step.Guard,
					},
				})
			}
			return program, nil
		},
	}
	return run.Simulate(r.Now(), samples)
}
