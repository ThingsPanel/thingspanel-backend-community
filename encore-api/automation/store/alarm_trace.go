package store

import (
	"context"
	"database/sql"
	"encoding/json"
)

// FreezeAlarmTrace runs only inside the transaction creating this transition.
func (s *Store) FreezeAlarmTrace(ctx context.Context, tx *sql.Tx, tenant, id string, trace map[string]any) error {
	var raw []byte
	if err := tx.QueryRowContext(ctx, "SELECT evidence FROM alarm_transitions WHERE tenant_id=$1 AND id=$2", tenant, id).Scan(&raw); err != nil {
		return err
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		obj = map[string]json.RawMessage{"original": raw}
	}
	data, err := json.Marshal(trace)
	if err != nil {
		return err
	}
	obj["notification"] = data
	data, err = json.Marshal(obj)
	if err != nil {
		return err
	}
	_, err = s.exec(ctx, tx, "UPDATE alarm_transitions SET evidence=$1 WHERE tenant_id=$2 AND id=$3", data, tenant, id)
	return err
}

// AttachAlarmTrace enriches history without returning the message body.
func (s *Store) AttachAlarmTrace(ctx context.Context, tenant, episode string, trs []*Transition) error {
	rows, err := s.DB.QueryContext(ctx, `SELECT id,idempotency_key,state,COALESCE(accepted_ref,''),payload FROM auto_outbox WHERE tenant_id=$1 AND kind='notification' AND scope_key=$2`, tenant, "alarm:"+episode)
	if err != nil {
		return err
	}
	defer rows.Close()
	byAction := map[string]*Transition{}
	for _, t := range trs {
		if t.TenantID == tenant {
			byAction["alarm:"+t.ID+":notify"] = t
		}
	}
	for rows.Next() {
		var event, action, state, request string
		var raw []byte
		if err := rows.Scan(&event, &action, &state, &request, &raw); err != nil {
			return err
		}
		t := byAction[action]
		if t == nil {
			continue
		}
		obj, ok := t.Evidence.(map[string]any)
		if !ok {
			obj = map[string]any{"original": t.Evidence}
			t.Evidence = obj
		}
		trace, ok := obj["notification"].(map[string]any)
		if !ok {
			var p struct {
				Policy   string `json:"policy_id"`
				Revision int64  `json:"group_revision"`
			}
			if json.Unmarshal(raw, &p) != nil {
				continue
			}
			trace = map[string]any{"policyId": p.Policy, "revision": p.Revision}
			obj["notification"] = trace
		}
		if state == "skipped" && trace["mode"] == "default" {
			trace["reason"] = "no_default"
		}
		trace["eventId"], trace["actionId"], trace["outboxState"], trace["requestId"] = event, action, state, request
	}
	return rows.Err()
}

// AddHistoricalBindingHints never replaces the recorded source. A saved binding
// predating the event is context, not proof that it won the evaluation.
func (s *Store) AddHistoricalBindingHints(ctx context.Context, ep *Episode, trs []*Transition) {
	var bindings []*Binding
	loaded := false
	revisions := map[int]*Rule{}
	for _, t := range trs {
		if t.TenantID != ep.TenantID || t.EpisodeID != ep.ID {
			continue
		}
		obj, _ := t.Evidence.(map[string]any)
		trace, _ := obj["notification"].(map[string]any)
		if trace == nil {
			continue
		}
		if trace["source"] == nil {
			trace["source"] = ep.Source
			trace["deviceId"] = ep.SubjectID
			trace["ruleId"] = ep.PolicyID
		}
		if trace["source"] != "detector" || trace["ruleId"] != ep.PolicyID || trace["deviceId"] != ep.SubjectID {
			continue
		}
		if !loaded {
			var err error
			bindings, err = s.ListBindingsForRule(ctx, ep.TenantID, ep.PolicyID)
			if err != nil {
				return
			}
			loaded = true
		}
		rule, ok := revisions[t.Revision]
		if !ok {
			rule, _ = s.GetRuleRevision(ctx, ep.PolicyID, t.Revision)
			revisions[t.Revision] = rule
		}
		if rule == nil || rule.TenantID != ep.TenantID || rule.Definition.TriggerScope == nil {
			continue
		}
		if hint := historicalBindingHint(bindings, ep, t, rule); hint != "" {
			trace["bindingHint"] = hint
		}
	}
}
func historicalBindingHint(bindings []*Binding, ep *Episode, t *Transition, rule *Rule) string {
	scope := rule.Definition.TriggerScope
	var hint string
	for _, b := range bindings {
		if b.TenantID != ep.TenantID || b.RuleID != ep.PolicyID || b.CreatedAt.After(t.CreatedAt) || b.UpdatedAt.After(t.CreatedAt) || !b.Enabled {
			continue
		}
		if b.DeviceID != "" && b.DeviceID == ep.SubjectID && b.Source == BindingSourceDevice && len(scope.DeviceConfigIDs) == 0 && scope.Matches(ep.SubjectID, "") {
			return BindingSourceDevice
		}
		if b.DeviceConfigID != "" && b.Source == BindingSourceTemplate && len(scope.DeviceIDs) == 0 && scope.Matches(ep.SubjectID, b.DeviceConfigID) {
			hint = BindingSourceTemplate
		}
	}
	return hint
}
