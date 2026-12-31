package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"encore.app/automation/ports"
	"encore.app/automation/store"
	alarms "github.com/ThingsPanel/thingspanel-common-components/pkg/alarmnotification"
)

// dispatchOne performs the outbound call for one intent and records the exact
// level of proof it obtained: accepted by the owner, rejected, or unknown.
func (r *Runtime) dispatchOne(ctx context.Context, item *store.OutboxItem) (bool, string, string, string, error) {
	// A cancelled run must not send new actions. This guard runs immediately
	// before the call, which is the strongest check available in this process;
	// the authoritative generation check belongs to the command owner (A10).
	if item.RunID != "" {
		status, err := r.store.RunStatus(ctx, item.RunID)
		if err == nil && status == StatusCancelled {
			_ = r.store.MarkOutbox(ctx, item.ID, "cancelled", "", "run cancelled before dispatch", r.Now())
			return false, "cancelled", "", "run cancelled before dispatch", nil
		}
	}

	switch item.Kind {
	case "command":
		var p struct {
			Kind       string `json:"kind"`
			DeviceID   string `json:"device_id"`
			Identifier string `json:"identifier"`
			Value      string `json:"value"`
		}
		if err := json.Unmarshal(item.Payload, &p); err != nil {
			_ = r.store.MarkOutbox(ctx, item.ID, "failed", "", err.Error(), r.Now())
			return false, "failed", "", err.Error(), nil
		}
		if p.Kind != string(ports.CommandAttribute) && p.Kind != string(ports.CommandCommand) {
			return r.finishDispatch(ctx, item, "failed", "", "仅允许写属性或下发命令，遥测只读", nil)
		}
		if r.cmds == nil {
			_ = r.store.MarkOutbox(ctx, item.ID, "unknown", "", "command owner not configured", r.Now())
			return false, "unknown", "", "command owner not configured", ports.ErrNotConfigured
		}
		res, err := r.cmds.Dispatch(ctx, ports.CommandRequest{
			Kind: ports.CommandKind(p.Kind), TenantID: item.TenantID, DeviceID: p.DeviceID,
			Identifier: p.Identifier, Value: p.Value, IdempotencyKey: item.IdempotencyKey,
			ScopeKey: item.ScopeKey, Generation: item.Generation,
		})
		return r.finishDispatch(ctx, item, res.State, res.Ref, res.Message, err)

	case "notification":
		return r.dispatchNotification(ctx, item)

	case "scene":
		return r.dispatchScene(ctx, item)

	default:
		_ = r.store.MarkOutbox(ctx, item.ID, "failed", "", "unsupported outbox kind: "+item.Kind, r.Now())
		return false, "failed", "", "unsupported outbox kind: " + item.Kind, nil
	}
}

// The core resolves the frozen selection as of occurred_at, including on retry.
func (r *Runtime) dispatchNotification(ctx context.Context, item *store.OutboxItem) (bool, string, string, string, error) {
	var p struct {
		ResolutionError string         `json:"resolution_error"`
		UseDefault      bool           `json:"use_default"`
		PolicyID        string         `json:"policy_id"`
		GroupRevision   int64          `json:"group_revision"`
		Subject         string         `json:"subject"`
		Text            string         `json:"text"`
		Vars            map[string]any `json:"variables"`
		OccurredAt      string         `json:"occurred_at"`
		ExpiresAt       string         `json:"expires_at"`
	}
	if err := json.Unmarshal(item.Payload, &p); err != nil {
		_ = r.store.MarkOutbox(ctx, item.ID, "failed", "", err.Error(), r.Now())
		return false, "failed", "", err.Error(), nil
	}
	if p.ResolutionError != "" {
		_ = r.store.MarkOutbox(ctx, item.ID, "unresolved", "", p.ResolutionError, r.Now())
		return false, "unresolved", "", p.ResolutionError, nil
	}
	if r.notif == nil {
		// The alarm or the run is already committed. A missing notification owner
		// costs the message, not the business fact.
		_ = r.store.MarkOutbox(ctx, item.ID, "unresolved", "", "notification owner not configured", r.Now())
		return false, "not_configured", "", "notification owner not configured", nil
	}
	occurred, occurredErr := time.Parse(time.RFC3339Nano, p.OccurredAt)
	expires, expiryErr := time.Parse(time.RFC3339Nano, p.ExpiresAt)
	if occurredErr != nil || expiryErr != nil || !expires.After(occurred) || p.UseDefault == (p.PolicyID != "") || (p.UseDefault && p.GroupRevision != 0) {
		const reason = "invalid_notification_intent"
		return false, "failed", "", reason, r.store.MarkOutbox(ctx, item.ID, "failed", "", reason, r.Now())
	}

	nativeAlarm := item.RunID == "" && item.StepID == "" && item.Generation == 0 && strings.HasPrefix(item.ScopeKey, "alarm:")
	attempt := alarms.NativeAttempt{TenantID: item.TenantID, EventID: item.ID, ActionID: item.IdempotencyKey,
		Attempt: item.Attempt, UseDefault: p.PolicyID == "", ExpiresAt: expires}
	if nativeAlarm && !r.store.MySQL {
		if item.State != "dispatched" || item.Attempt < 1 {
			return false, "", "", "", alarms.ErrDispatchStale
		}
		if !r.Now().Before(expires) {
			result, err := attempt.Finish(ctx, r.store.DB, r.Now(), alarms.Intake{State: "acceptance_unknown"}, nil)
			return false, result.State, "", result.Reason, err
		}
	}
	res, err := r.notif.Submit(ctx, ports.NotificationRequest{
		TenantID: item.TenantID, PolicyID: p.PolicyID, UseDefault: p.UseDefault, GroupRevision: p.GroupRevision,
		Subject: p.Subject, Text: p.Text, Variables: p.Vars,
		SourceEventID: item.ID, ActionID: item.IdempotencyKey,
		OccurredAt: occurred, ExpiresAt: expires, IdempotencyKey: item.IdempotencyKey,
	})
	if err != nil && res.State == "" {
		res.State = ports.NotificationAcceptanceUnknown
	}

	if nativeAlarm {
		receipt := alarms.NativeIntake(res.State, res.Message, res.NotificationID, res.DeliveryIDs)
		if !r.store.MySQL {
			result, saveErr := attempt.Finish(ctx, r.store.DB, r.Now(), receipt, err)
			return saveErr == nil && result.State == "handed_off", result.State, res.NotificationID, result.Reason, saveErr
		}
		if receipt.IntakeStatus == "blocked" && receipt.BlockedReason != "no_default" {
			body, _ := json.Marshal(map[string]string{
				"reason": "notification_blocked", "intake_status": "blocked", "notification_id": receipt.NotificationID,
			})
			err := r.store.MarkOutboxWithDetail(ctx, item.ID, "failed", receipt.NotificationID, "notification_blocked", body, r.Now())
			return false, "blocked", receipt.NotificationID, "notification_blocked", err
		}
		if receipt.State == ports.NotificationAccepted && (err != nil || !receipt.Ready(item.TenantID, item.IdempotencyKey)) {
			return false, "unresolved", "", "incomplete_intake", r.store.MarkOutbox(ctx, item.ID, "unresolved", "", "incomplete_intake", r.Now())
		}
	}
	switch res.State {
	case ports.NotificationAccepted:
		// handed_off is deliberately not "delivered": the core owns the message
		// from here, and claiming more than that is how "已发送" ends up meaning
		// nothing.
		detail := map[string]any{
			"reason": "handed_off_to_notification_core", "notification_id": res.NotificationID,
			"delivery_ids": res.DeliveryIDs, "intake_status": res.Message,
			"note": "已交给通知核心受理，不代表终端已收到",
		}
		body, _ := json.Marshal(detail)
		_ = r.store.MarkOutboxWithDetail(ctx, item.ID, "handed_off", res.NotificationID, res.Message, body, r.Now())
		r.confirmNotificationStep(ctx, item, "handed_off", detail)
		return true, "handed_off", res.NotificationID, res.Message, nil

	case ports.NotificationProviderUnknown:
		// The core accepted but cannot say what the provider did. Resending from
		// here would bypass the core, so the intent stops and stays visible.
		detail := map[string]any{
			"reason": "provider_outcome_unknown", "notification_id": res.NotificationID,
			"delivery_ids": res.DeliveryIDs, "intake_status": res.Message,
			"note": "通知核心已受理但供应商结果未知，不由本服务重发",
		}
		body, _ := json.Marshal(detail)
		_ = r.store.MarkOutboxWithDetail(ctx, item.ID, "unresolved", res.NotificationID, res.Message, body, r.Now())
		r.confirmNotificationStep(ctx, item, "provider_unknown", detail)
		return false, "provider_unknown", res.NotificationID, res.Message, nil

	case ports.NotificationFailed:
		if p.UseDefault && res.Message == "no_default" && res.NotificationID != "" {
			return false, "skipped", res.NotificationID, res.Message, r.store.MarkOutbox(ctx, item.ID, "skipped", res.NotificationID, res.Message, r.Now())
		}
		if res.NotificationID != "" {
			detail := map[string]any{"reason": "notification_blocked", "notification_id": res.NotificationID,
				"intake_status": "blocked", "blocked_reason": res.Message, "note": "通知计划被阻止，未生成投递"}
			body, _ := json.Marshal(detail)
			if err := r.store.MarkOutboxWithDetail(ctx, item.ID, "failed", res.NotificationID, res.Message, body, r.Now()); err != nil {
				return false, "failed", res.NotificationID, res.Message, err
			}
			r.confirmNotificationStep(ctx, item, "failed", detail)
			return false, "blocked", res.NotificationID, res.Message, nil
		}
		_ = r.store.MarkOutbox(ctx, item.ID, "failed", res.NotificationID, res.Message, r.Now())
		return false, "failed", "", res.Message, nil

	default:
		// Acceptance unknown: the request may or may not have arrived. Replaying
		// the same frozen intent with the same key is safe, and that is the only
		// retry this service performs.
		now := r.Now()
		if !now.Before(expires) {
			return false, "unresolved", "", res.Message, r.store.MarkOutbox(ctx, item.ID, "unresolved", "", res.Message, now)
		}
		return false, "acceptance_unknown", "", res.Message, r.store.MarkOutbox(ctx, item.ID, "dispatched", "", res.Message, notificationRetryAt(now, expires, item.Attempt))
	}
}

func notificationRetryAt(now, expires time.Time, attempt int) time.Time {
	if attempt > 6 {
		attempt = 6
	}
	if attempt < 1 {
		attempt = 1
	}
	next := now.Add(inFlightRetry << (attempt - 1))
	if next.After(expires) {
		return expires
	}
	return next
}

// confirmNotificationStep records the intake outcome on the step, so the run
// detail shows "handed off to the notification core" instead of a bare success.
func (r *Runtime) confirmNotificationStep(ctx context.Context, item *store.OutboxItem, status string, detail map[string]any) {
	if item.StepID == "" {
		return
	}
	body, _ := json.Marshal(detail)
	_ = r.store.UpdateStepStatus(ctx, item.StepID, status, string(body))
}

// finishDispatch turns the owner's answer into an outbox state.
//
// The distinction that matters is "may I send this again?":
//
//   - accepted            → accepted, terminal
//   - failed / conflict   → failed, terminal (a key reuse is a bug, not a retry)
//   - superseded          → cancelled, terminal: a newer trigger already won, so
//     this intent must never reach a device, and the run it belongs to is
//     recorded as superseded rather than failed
//   - in_flight           → dispatched, short retry: an identical attempt is
//     still running; asking again shortly will replay its result
//   - unknown             → unresolved, terminal: the previous attempt died
//     mid-flight. Retrying with the same key cannot succeed and retrying with a
//     new key would risk a second physical action, so a human must reconcile it.
func (r *Runtime) finishDispatch(ctx context.Context, item *store.OutboxItem, state, ref, msg string, err error) (bool, string, string, string, error) {
	if err != nil && state == "" {
		state = ports.CommandUnknown
	}
	switch state {
	case ports.CommandAccepted:
		_ = r.store.MarkOutbox(ctx, item.ID, "accepted", ref, msg, r.Now())
		r.confirmStep(ctx, item, "accepted", "accepted_by_command_owner")
		return true, "accepted", ref, msg, nil

	case ports.CommandFailed, ports.CommandConflict:
		_ = r.store.MarkOutbox(ctx, item.ID, "failed", "", msg, r.Now())
		return false, "failed", "", msg, nil

	case ports.CommandSuperseded:
		_ = r.store.MarkOutbox(ctx, item.ID, "cancelled", ref, msg, r.Now())
		r.confirmStep(ctx, item, "cancelled", "superseded_by_newer_generation")
		r.recordSuperseded(ctx, item, msg)
		return false, "superseded", ref, msg, nil

	case ports.CommandInFlight:
		// Not an error: the first attempt owns the key and will record an
		// outcome. Asking again in a few seconds replays it.
		_ = r.store.MarkOutbox(ctx, item.ID, "dispatched", ref, msg, r.Now().Add(inFlightRetry))
		return false, "in_flight", ref, msg, nil

	default:
		// Unknown keeps the intent visible but stops the automatic retry loop:
		// the same key will keep answering "unknown", and a new key would be a
		// blind resend of a possibly-executed non-idempotent action.
		_ = r.store.MarkOutbox(ctx, item.ID, "unresolved", ref, msg, r.Now())
		if err == nil {
			err = errors.New(msg)
		}
		return false, "unknown", ref, msg, nil
	}
}

// inFlightRetry is deliberately shorter than the transport retry: the answer is
// expected to change within one request lifetime.
const inFlightRetry = 5 * time.Second

// confirmStep closes the loop between a retried intent and the step that
// produced it.
//
// Without this, a step whose first attempt answered "still processing" would
// stay "unknown" forever while its outbox row later succeeded — the execution
// record and the intent would disagree, and the operator would see a failed step
// for an action that did reach the device.
func (r *Runtime) confirmStep(ctx context.Context, item *store.OutboxItem, status, reason string) {
	if item.StepID == "" {
		return
	}
	current, err := r.store.StepStatus(ctx, item.StepID)
	if err != nil || current != "unknown" {
		// Only an undecided step is completed here. A step that already reached
		// a terminal state keeps the outcome it actually had.
		return
	}
	detail, _ := json.Marshal(map[string]any{"reason": reason, "outbox_id": item.ID})
	_ = r.store.UpdateStepStatus(ctx, item.StepID, status, string(detail))
	if item.RunID != "" {
		_ = r.store.UpdateTargetStatus(ctx, item.RunID, deviceIDOf(item), status, "", reason)
	}
}

// deviceIDOf reads the device out of the stored intent so a retry can update the
// same target row it belongs to.
func deviceIDOf(item *store.OutboxItem) string {
	var p struct {
		DeviceID string `json:"device_id"`
	}
	_ = json.Unmarshal(item.Payload, &p)
	return p.DeviceID
}

// recordSuperseded marks the run so the execution record explains why an action
// never happened, instead of leaving it looking like a silent success.
func (r *Runtime) recordSuperseded(ctx context.Context, item *store.OutboxItem, msg string) {
	if item.RunID == "" {
		return
	}
	_ = r.store.CancelRun(ctx, item.RunID, "superseded: "+msg, r.Now())
}

// DispatchOutbox drains due intents. It is called by the timer loop and by the
// recovery path after a restart.
func (r *Runtime) DispatchOutbox(ctx context.Context, limit int) (int, error) {
	items, err := r.store.ClaimOutbox(ctx, limit)
	if err != nil {
		return 0, err
	}
	for _, item := range items {
		if _, _, _, _, err := r.dispatchOne(ctx, item); err != nil {
			// A port that is not configured is a deployment gap, not a rule bug;
			// leave the intent pending with its reason visible.
			continue
		}
	}
	return len(items), nil
}

// DispatchByID is used by tests and by the manual "retry now" endpoint.
func (r *Runtime) DispatchByID(ctx context.Context, itemID string) error {
	item, err := r.store.GetOutbox(ctx, itemID)
	if err != nil {
		return err
	}
	_, _, _, _, err = r.dispatchOne(ctx, item)
	return err
}

func outboxSummary(items []*store.OutboxItem) map[string]int {
	out := map[string]int{}
	for _, i := range items {
		out[i.State]++
	}
	return out
}
