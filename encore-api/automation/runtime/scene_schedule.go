package runtime

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"encore.app/automation/domain"
	"encore.app/automation/store"
	scene "github.com/ThingsPanel/thingspanel-common-components/pkg/sceneautomation"
)

// CheckScheduleTargets holds the rule stable through the caller's transaction.
// Requests supply a live device permission check. The scheduler runs for the
// enabled tenant rule and resolves its targets again at admission.
func (r *Runtime) CheckScheduleTargets(ctx context.Context, tx *sql.Tx, tenant, id string, tenantWide bool, can func(string) bool) (bool, error) {
	rule := &store.Rule{ID: id, TenantID: tenant}
	var raw []byte
	err := tx.QueryRowContext(ctx, `SELECT definition,enabled FROM auto_rules WHERE tenant_id=$1 AND id=$2
		AND kind IN ('scene','automation') AND deleted_at IS NULL FOR SHARE`, tenant, id).Scan(&raw, &rule.Enabled)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err = json.Unmarshal(raw, &rule.Definition); err != nil {
		return false, err
	}
	if !tenantWide && (can == nil || !fixedScheduleTargets(rule.Definition)) {
		return false, nil
	}
	return r.scheduleTargets(ctx, rule, can)
}

// A directory answer scoped to the current user cannot bound a later
// sessionless expansion by label, template, type, area or child scene.
func fixedScheduleTargets(d domain.Definition) bool {
	t := d.Targets
	if len(t.DeviceIDs) == 0 || len(t.DeviceConfigIDs)+len(t.AreaIDs)+len(t.Labels)+len(t.DeviceTypes) > 0 || t.IncludeSubAreas {
		return false
	}
	var fixed func([]domain.Step) bool
	fixed = func(steps []domain.Step) bool {
		for _, step := range steps {
			if step.Kind == domain.StepActivateScene || !fixed(step.Then) || !fixed(step.Else) {
				return false
			}
			ref := step.DeviceRef
			if ref != "" && ref != "self" && ref != "target" && !slices.Contains(t.DeviceIDs, ref) {
				return false
			}
		}
		return true
	}
	return fixed(d.Steps)
}

func (r *Runtime) scheduleTargets(ctx context.Context, rule *store.Rule, can func(string) bool) (bool, error) {
	if r.dir == nil {
		return false, errors.New("schedule device directory unavailable")
	}
	// A schedule has no trigger device. It cannot stand in for an alarm
	// reading or bypass a native device-trigger restriction.
	d := rule.Definition
	if !rule.Enabled || d.TriggerScope != nil || (d.Kind == domain.KindAutomation && d.Recovery != nil && slices.ContainsFunc(d.Steps, func(s domain.Step) bool { return s.Kind == domain.StepAlarm })) {
		return false, nil
	}
	targets, err := r.resolveTargets(ctx, rule, "")
	if err != nil {
		return false, err
	}
	for _, target := range targets {
		if target.DeviceID == "" || target.Status != "selected" || (can != nil && !can(target.DeviceID)) {
			return false, nil
		}
	}
	return len(targets) > 0, nil
}

// Called exclusively by the native FireDue pass. Release the batch transaction
// before taking any individual lease through materialization.
func (r *Runtime) fireScheduledScenes(ctx context.Context, limit int) (ScheduleTick, error) {
	var out ScheduleTick
	if limit <= 0 || limit > ScheduleBatch {
		limit = ScheduleBatch
	}
	var claims []scene.Claim
	err := r.store.WithTx(ctx, func(tx *sql.Tx) error {
		var err error
		claims, err = scene.ClaimDueTx(ctx, tx, r.workerID, limit)
		return err
	})
	if err != nil {
		return out, err
	}
	check := func(ctx context.Context, tx *sql.Tx, tenant, rule string) (bool, error) {
		return r.CheckScheduleTargets(ctx, tx, tenant, rule, true, nil)
	}
	for _, claim := range claims {
		var m scene.Materialized
		err := r.store.WithTx(ctx, func(tx *sql.Tx) error {
			var err error
			m, err = scene.MaterializeTx(ctx, tx, claim, check)
			return err
		})
		if errors.Is(err, scene.ErrStaleClaim) {
			continue
		}
		if err != nil || m.InvalidReason != "" {
			out.Failed++
			continue
		}
		if m.PendingID != "" {
			out.Materialized++
		}
		if m.Duplicate {
			out.Duplicates++
		}
		if m.Missed > 0 {
			out.Misfired++
		}
		if m.Skipped {
			out.Skipped++
		}
	}
	now := r.Now()
	fires, err := r.store.ClaimFires(ctx, now, limit, r.workerID, ScheduleLease)
	if err != nil {
		return out, err
	}
	for _, f := range fires {
		state, id, reason, err := r.scheduledDecision(ctx, f, now)
		if err != nil || r.store.SettleFire(ctx, f, r.workerID, state, id, reason) != nil {
			// A failed COMMIT is uncertain. Leave the original lease for replay.
			out.Failed++
			continue
		}
		if f.Attempt > 1 && f.RunID == "" {
			out.Recovered++
		}
		switch state {
		case store.FireDone:
			out.Executed++
		case store.FireSkipped:
			out.Skipped++
		case store.FireFailed:
			out.Failed++
		}
	}
	return out, nil
}

func (r *Runtime) scheduledDecision(ctx context.Context, f *store.Fire, now time.Time) (state, id, reason string, err error) {
	if f.RunID != "" {
		// The existing worker drives execution. Reconciliation never starts a run.
		run, err := r.store.GetRun(ctx, f.TenantID, f.RunID)
		if err != nil {
			return "", "", "", err
		}
		if run.RuleID != f.RuleID || run.TriggerEventID != f.ID {
			return "", "", "", scene.ErrTriggerRun
		}
		return scheduleResult(run.Status, run.ID, run.ReasonCode)
	}
	if f.Attempt > MaxFireAttempts {
		return store.FireFailed, "", "超过恢复上限", nil
	}
	rule, err := r.store.GetRule(ctx, f.TenantID, f.RuleID)
	if errors.Is(err, store.ErrNotFound) {
		return store.FireSkipped, "", "规则不可用", nil
	}
	if err != nil {
		return "", "", "", err
	}
	t := scene.Trigger{TenantID: f.TenantID, RuleID: f.RuleID, Revision: rule.Revision, Source: scene.TriggerFire,
		TriggerID: f.ID, LeaseOwner: r.workerID, Attempt: f.Attempt}
	check := func(ctx context.Context, _ scene.Trigger) (bool, error) {
		return r.scheduleTargets(ctx, rule, nil)
	}
	admitted := false
	admit := func(ctx context.Context, t scene.Trigger, id string) error {
		ctx = store.WithFireClaim(ctx, t.LeaseOwner, t.Attempt)
		res := domain.Result{Verdict: domain.VerdictTrue, Reasons: []domain.Reason{{Code: "schedule_fired", Message: "定时触发：" + f.ScheduledFor.UTC().Format(time.RFC3339)}}}
		_, err := r.acceptRunWithIdentity(ctx, rule, "", f.ID, cause{EventID: f.ID}, res, now, id, true)
		admitted = err == nil
		return err
	}
	run, err := scene.AdmitTrigger(ctx, r.store.DB, t, check, admit)
	if errors.Is(err, scene.ErrTriggerDenied) {
		return store.FireSkipped, "", "计划、规则或设备授权不可用", nil
	}
	if err != nil {
		return "", "", "", err
	}
	// Admission has committed and the lease has been checked again. Give
	// this tick's new run to the normal executor before draining the outbox.
	// Replay only reconciles the prior decision.
	if admitted && run.Status == StatusAccepted {
		if _, err := r.executeRun(ctx, run.RunID); err != nil {
			return "", "", "", err
		}
		current, err := r.store.GetRun(ctx, f.TenantID, run.RunID)
		if err != nil {
			return "", "", "", err
		}
		return scheduleResult(current.Status, current.ID, current.ReasonCode)
	}
	return scheduleResult(run.Status, run.RunID, run.ReasonCode)
}

func scheduleResult(status, id, reason string) (string, string, string, error) {
	switch status {
	case StatusAccepted, StatusRunning, StatusQueued:
		return store.FireRunning, id, "", nil
	case StatusSucceeded:
		return store.FireDone, id, "", nil
	case StatusIgnored, StatusRejected, StatusExpired, StatusCancelled:
		return store.FireSkipped, id, reason, nil
	default:
		return store.FireFailed, id, reason, nil
	}
}
