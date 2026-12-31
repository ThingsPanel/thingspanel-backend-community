package runtime

import (
	"context"
	"github.com/ThingsPanel/thingspanel-common-components/pkg/sceneautomation/rules"
	"time"

	"encore.app/automation/domain"
	"encore.app/automation/store"
)

type ExplainVerdict = rules.ExplainVerdict
type ExplainResult = rules.ExplainResult[ExplainRun]
type ExplainRun struct {
	Run    *store.Run
	Steps  []*store.Step
	Target []store.Target
	// CommandRefs are the device command ids the owner returned, so a customer
	// can jump from the record to the original command.
	CommandRefs []string
}
type ExplainPending = rules.ExplainPending
type ExplainInput = rules.ExplainInput
type ExplainEvidence = rules.ExplainEvidence

const (
	ExplainFired              = rules.ExplainFired
	ExplainWaitingForDuration = rules.ExplainWaitingForDuration
	ExplainConditionNotMet    = rules.ExplainConditionNotMet
	ExplainUndetermined       = rules.ExplainUndetermined
	ExplainNoData             = rules.ExplainNoData
	ExplainNotFired           = rules.ExplainNotFired
)

func (r *Runtime) Explain(ctx context.Context, rule *store.Rule, deviceID string,
	from, to time.Time) (*ExplainResult, error) {

	now := r.Now()
	source := rules.ExplanationSource[ExplainRun]{
		Runs: func(from, to time.Time, limit int) ([]*ExplainRun, error) {
			var details []*ExplainRun
			runs, err := r.store.ListRuns(ctx, rule.TenantID, rule.ID, deviceID, limit)
			if err != nil {
				return nil, err
			}
			for _, run := range runs {
				if run.StartedAt.Before(from) || run.StartedAt.After(to) {
					continue
				}
				detail, err := r.explainRun(ctx, run)
				if err != nil {
					return nil, err
				}
				details = append(details, detail)
			}

			return details, nil
		},
		Scope: func() *domain.Result { return r.TriggerScopeResult(ctx, rule, deviceID) },
		Pending: func() *ExplainPending {
			scope := ScopeKey(&rule.Definition, rule.ID, deviceID)
			if pending, err := r.store.GetPending(ctx, scope); err == nil && pending != nil {

				return &ExplainPending{
					ScopeKey: pending.ScopeKey, StartedAt: pending.StartedAt, Deadline: pending.Deadline,
					LastEvidenceAt: pending.LastEvidenceAt, RequireBefore: pending.RequireProcessedBefore,
					DeferCount: pending.DeferCount,
				}

			}
			return nil
		},
		Evaluate: func() domain.Result {
			return domain.Evaluate(rule.Definition.Trigger, r.evalContext(ctx, rule, deviceID, nil, now))
		},
		Latest: func(id string, signal domain.SignalKind, key string) (domain.Sample, bool, error) {
			return r.store.LatestState(ctx, id, signal, key)
		},
	}
	return rules.Explain(source, rule.ID, deviceID, rule.Definition.Trigger, now, from, to)
}
func (r *Runtime) explainRun(ctx context.Context, run *store.Run) (*ExplainRun, error) {
	steps, err := r.store.ListSteps(ctx, run.ID)
	if err != nil {
		return nil, err
	}
	targets, err := r.store.ListTargets(ctx, run.ID)
	if err != nil {
		return nil, err
	}
	items, err := r.store.OutboxForRun(ctx, run.ID)
	if err != nil {
		return nil, err
	}
	out := &ExplainRun{Run: run, Steps: steps, Target: targets}
	for _, item := range items {
		if item.AcceptedRef != "" {
			out.CommandRefs = append(out.CommandRefs, item.AcceptedRef)
		}
	}
	return out, nil
}
