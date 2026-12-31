package runtime

import (
	"encoding/json"
	"encore.app/automation/domain"
)

// Only immediate, single-point threshold rules opt into edge triggering.
func linkedAlarm(d domain.Definition) (domain.Step, bool) {
	var alarm domain.Step
	if d.Kind != domain.KindAutomation || d.Recovery == nil {
		return alarm, false
	}
	leaf := func(t domain.Trigger) (domain.Condition, bool) {
		if t.For != 0 || len(t.Groups) != 1 || len(t.Groups[0].Conditions) != 1 {
			return domain.Condition{}, false
		}
		c := t.Groups[0].Conditions[0]
		switch c.Operator {
		case domain.OpGt, domain.OpGte, domain.OpLt, domain.OpLte:
			return c, true
		}
		return c, false
	}
	a, ok := leaf(d.Trigger)
	b, valid := leaf(*d.Recovery)
	if !ok || !valid || a.Key != b.Key || a.Signal != b.Signal || a.Source != b.Source || a.DeviceID != b.DeviceID {
		return alarm, false
	}
	for _, s := range d.Steps {
		switch s.Kind {
		case domain.StepBranch, domain.StepWait:
			return alarm, false
		case domain.StepAlarm:
			if alarm.Kind != "" || s.Value == TransitionClear || s.AlarmPolicyID == "" {
				return alarm, false
			}
			alarm = s
		}
	}
	return alarm, alarm.Kind != ""
}

func linkProgram(d domain.Definition, snapshot json.RawMessage) []Instruction {
	var meta struct {
		Edge string `json:"link_edge"`
	}
	if d.Recovery != nil && json.Unmarshal(snapshot, &meta) == nil && meta.Edge == TransitionClear {
		alarm, ok := linkedAlarm(d)
		if timedAlarm(d) {
			alarm, ok = d.Steps[0], true
		}
		if !ok {
			return nil
		}
		alarm.Value = TransitionClear
		return Compile([]domain.Step{alarm})
	}
	return Compile(d.Steps)
}
