package runtime

import (
	"context"
	"encore.app/automation/domain"
	"encore.app/automation/ports"
	"encore.app/automation/store"
	"strings"
	"time"
)

type alarmObservation struct {
	Rule     string         `json:"rule"`
	At       time.Time      `json:"observed_at"`
	Readings []alarmReading `json:"readings"`
}
type alarmReading struct {
	Key, Actual, Expected, Unit string
	Telemetry                   bool
}

func observation(name string, reasons []domain.Reason, id string, tr domain.Trigger, at time.Time) *alarmObservation {
	o := &alarmObservation{Rule: name, At: at}
	for _, v := range reasons {
		if v.Code != "condition_met" || v.DeviceID != id || v.Key == "" || v.Actual == "" {
			continue
		}
		for _, g := range tr.Groups {
			for _, c := range g.Conditions {
				if c.Key == v.Key && c.Operator+" "+c.Value == v.Expected && (c.DeviceID == "" || c.DeviceID == id) {
					o.Readings = append(o.Readings, alarmReading{v.Key, v.Actual, v.Expected, c.Unit, c.Signal == domain.SignalTelemetry})
					goto matched
				}
			}
		}
	matched:
	}
	if len(o.Readings) == 0 {
		return nil
	}
	return o
}

func (r *Runtime) alarmMetadata(ctx context.Context, tenant, id string) ports.AlarmMetadata {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if d, ok := r.dir.(ports.AlarmDirectory); ok {
		if m, err := d.AlarmMetadata(ctx, tenant, id); err == nil {
			return m
		}
	} else if d, ok := r.deviceByID(ctx, tenant, id); ok && d.ID == id && d.TenantID == tenant {
		return ports.AlarmMetadata{DeviceName: d.Name}
	}
	return ports.AlarmMetadata{}
}

func alarmMail(rule *store.Rule, ep *store.Episode, kind string, in decisionInput, m ports.AlarmMetadata, now time.Time) (string, string) {
	action := "告警触发"
	tr := rule.Definition.Trigger
	if kind == TransitionClear {
		action = "告警恢复"
		if rule.Definition.Recovery != nil {
			tr = *rule.Definition.Recovery
		}
	}
	o := in.c.Scene
	if o == nil {
		o = observation("", in.res.Reasons, ep.SubjectID, tr, in.c.ObservedAt)
	}
	device := m.DeviceName
	if device == "" {
		device = ep.SubjectID
	}
	lines := []string{action + "：" + rule.Name, "设备：" + device}
	if m.TemplateName != "" {
		lines = append(lines, "设备模板："+m.TemplateName)
	}
	if ep.Level != "" {
		level := ep.Level
		if label := map[string]string{"H": "高", "M": "中", "L": "低"}[level]; label != "" {
			level = label + "（" + level + "）"
		}
		lines = append(lines, "告警级别："+level)
	}
	at, label := in.c.ObservedAt, "事件时间"
	if o != nil {
		if o.Rule != "" {
			lines = append(lines, "联动规则："+o.Rule)
		}
		at = o.At
		for _, v := range o.Readings {
			name, unit := v.Key, v.Unit
			if v.Telemetry {
				f := m.Measurements[v.Key]
				if f.Name != "" {
					name = f.Name
				}
				if unit == "" {
					unit = f.Unit
				}
			}
			if unit != "" {
				unit = " " + unit
			}
			lines = append(lines, "实测"+name+"："+v.Actual+unit, "条件："+name+" "+v.Expected+unit)
		}
	}
	if at.IsZero() {
		at, label = in.now, "告警时间"
	}
	if at.IsZero() {
		at = now
	}
	lines = append(lines, label+"："+at.In(time.FixedZone("UTC+8", 8*3600)).Format("2006-01-02 15:04:05 -07:00"))
	return "设备" + action, strings.Join(lines, "\n")
}
