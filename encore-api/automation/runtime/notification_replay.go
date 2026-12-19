package runtime

import (
	"context"
	"encoding/json"

	"encore.app/automation/store"
)

// A resumed step has been marked pending by UpsertStep. Restore its original
// terminal result without contacting the notification owner again.
func (r *Runtime) restoreNotificationStep(ctx context.Context, stepID string, item *store.OutboxItem) (bool, string, string, string, error) {
	var frozen struct {
		Outcome json.RawMessage `json:"outcome"`
	}
	if err := json.Unmarshal(item.Payload, &frozen); err != nil {
		return false, "failed", "", "", err
	}
	status, state := "failed", "failed"
	switch item.State {
	case "handed_off":
		status, state = "handed_off", "handed_off"
	case "unresolved":
		if item.AcceptedRef != "" {
			status, state = "provider_unknown", "provider_unknown"
		}
	case "failed":
		if item.AcceptedRef != "" {
			state = "blocked"
		}
	}
	if len(frozen.Outcome) == 0 {
		frozen.Outcome, _ = json.Marshal(map[string]string{"reason": state, "message": item.LastError, "notification_id": item.AcceptedRef})
	}
	err := r.store.UpdateStepStatus(ctx, stepID, status, string(frozen.Outcome))
	return state == "handed_off", state, item.AcceptedRef, item.LastError, err
}
