package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"encore.app/automation/domain"
	"encore.app/automation/store"
	alarms "github.com/ThingsPanel/thingspanel-common-components/pkg/alarmnotification"
)

// The original evaluator owns comparisons and units. Keep manual scenes,
// multi-step actions, detectors and immediate alarm links on their own paths.
func timedCandidate(d domain.Definition) bool {
	return d.Kind == domain.KindAutomation && d.Recovery != nil &&
		(d.Trigger.For != 0 || d.Recovery.For != 0) && len(d.Steps) == 1 &&
		d.Steps[0].Kind == domain.StepAlarm && d.Steps[0].DeviceRef == "self"
}

func timedAlarm(d domain.Definition) bool {
	if !timedCandidate(d) {
		return false
	}
	raw, err := json.Marshal(d)
	return err == nil && alarms.IsThreshold(raw)
}

func alarmWindow(rule *store.Rule, device string) (alarms.WindowRule, error) {
	body, err := json.Marshal(rule.Definition)
	if err != nil {
		return alarms.WindowRule{}, err
	}
	t, err := alarms.ParseThreshold(body)
	if err != nil || t.DeviceID != device {
		return alarms.WindowRule{}, alarms.ErrAlarmRule
	}
	return alarms.WindowRule{TenantID: rule.TenantID, RuleID: rule.ID, DeviceID: device,
		Revision: rule.Revision, Version: rule.Version, Threshold: t}, nil
}

func (r *Runtime) observeAlarm(ctx context.Context, rule *store.Rule, sample domain.Sample, origin cause, now time.Time) error {
	w, err := alarmWindow(rule, sample.DeviceID)
	if err != nil {
		return err
	}
	if r.TriggerScopeResult(ctx, rule, sample.DeviceID) != nil {
		return alarms.ErrAlarmDenied
	}
	c := r.evalContext(ctx, rule, sample.DeviceID, &sample, now)
	high := domain.Evaluate(rule.Definition.Trigger, c)
	low := domain.Evaluate(*rule.Definition.Recovery, c)
	return alarms.ObserveThreshold(ctx, r.store.DB, w, alarms.Evidence{Signal: string(sample.Signal), Key: sample.Key,
		Sequence: sample.Seq, EventID: sample.EventID, Root: origin.Root, Hop: origin.Hop,
		Trigger: string(high.Verdict), Recovery: string(low.Verdict)}, now)
}

func (r *Runtime) fireAlarmWindow(ctx context.Context, p *store.Pending, now time.Time) string {
	rule, err := r.store.GetRule(ctx, p.TenantID, p.RuleID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return "deferred"
	}
	w := alarms.WindowRule{TenantID: p.TenantID, RuleID: p.RuleID, DeviceID: p.DeviceID}
	if err == nil && rule.Enabled && rule.Revision == p.Revision && timedAlarm(rule.Definition) &&
		r.TriggerScopeResult(ctx, rule, p.DeviceID) == nil && r.dir != nil {
		candidate, parseErr := alarmWindow(rule, p.DeviceID)
		if parseErr == nil {
			devices, lookupErr := r.dir.ByIDs(ctx, p.TenantID, []string{p.DeviceID})
			if lookupErr != nil {
				return "deferred"
			}
			if len(devices) == 1 && devices[0].ID == p.DeviceID && devices[0].TenantID == p.TenantID {
				w = candidate
			}
		}
	}
	claim, err := alarms.ClaimWindow(ctx, r.store.DB, w, p.ScopeKey, p.EvidenceSeq, now)
	if errors.Is(err, alarms.ErrWindowDropped) {
		return "dropped"
	}
	if err != nil || claim == nil {
		return "deferred"
	}
	tr := rule.Definition.Trigger
	if claim.Kind == TransitionClear {
		tr = *rule.Definition.Recovery
	}
	res := domain.Evaluate(tr, r.evalContext(ctx, rule, p.DeviceID, nil, now))
	if res.Verdict != domain.VerdictTrue {
		if err := claim.Finish(ctx, r.store.DB); err != nil {
			return "deferred"
		}
		return "dropped"
	}
	c := cause{Root: claim.Root, Hop: claim.Hop, ObservedAt: claim.ObservedAt, linkEdge: claim.Kind}
	run, err := r.acceptRunWithIdentity(ctx, rule, p.DeviceID, "", c, res, now, claim.RunID, false)
	if err != nil {
		return "deferred"
	}
	if err = claim.Finish(ctx, r.store.DB); err != nil {
		return "deferred"
	}
	if run == nil || run.Status == StatusRejected || run.Status == StatusIgnored {
		return "dropped"
	}
	return "fired"
}

func (r *Runtime) ValidateAlarmLink(ctx context.Context, tenant string, previous *store.Rule, d domain.Definition) error {
	policyChange := d.Kind == domain.KindAlarm && (previous != nil ||
		(d.Alarm != nil && len(d.Alarm.Sources) == 1 && d.Alarm.Sources[0] == "event" &&
			len(d.Alarm.AllowedSources) == 1 && d.Alarm.AllowedSources[0] == "automation"))
	if !policyChange && !timedCandidate(d) && (previous == nil || !timedAlarm(previous.Definition)) {
		return nil
	}
	raw, err := json.Marshal(d)
	if err != nil {
		return err
	}
	var old []byte
	if previous != nil {
		old, err = json.Marshal(previous.Definition)
		if err != nil {
			return err
		}
	}
	if err = alarms.ValidateRuleChange(old, raw); err != nil {
		return err
	}
	if policyChange {
		return nil
	}
	if r.store.MySQL || r.dir == nil {
		return alarms.ErrAlarmDenied
	}
	t, err := alarms.ParseThreshold(raw)
	if err != nil {
		return err
	}
	policy, err := r.store.GetRule(ctx, tenant, t.PolicyID)
	if err != nil {
		return alarms.ErrAlarmDenied
	}
	body, err := json.Marshal(policy.Definition)
	if err != nil {
		return err
	}
	if err = alarms.ValidateAlarmTarget(t, policy.ID, body, policy.Enabled); err != nil {
		return err
	}
	devices, err := r.dir.ByIDs(ctx, tenant, []string{t.DeviceID})
	if err != nil || len(devices) != 1 || devices[0].ID != t.DeviceID || devices[0].TenantID != tenant {
		return alarms.ErrAlarmDenied
	}
	return nil
}
