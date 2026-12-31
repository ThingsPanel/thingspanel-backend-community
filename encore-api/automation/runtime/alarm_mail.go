package runtime

import (
	"context"
	"time"

	"encore.app/automation/domain"
	"encore.app/automation/ports"
	"encore.app/automation/store"

	alarms "github.com/ThingsPanel/thingspanel-common-components/pkg/alarmnotification"
)

type alarmObservation = alarms.MailObservation
type alarmReading = alarms.MailReading

func observation(name string, reasons []domain.Reason, id string, tr domain.Trigger, at time.Time) *alarmObservation {
	o := &alarmObservation{Rule: name, At: at}
	for _, v := range reasons {
		if v.Code != "condition_met" || v.DeviceID != id || v.Key == "" || v.Actual == "" {
			continue
		}
		for _, g := range tr.Groups {
			for _, c := range g.Conditions {
				if c.Key == v.Key && c.Operator+" "+c.Value == v.Expected && (c.DeviceID == "" || c.DeviceID == id) {
					o.Readings = append(o.Readings, alarmReading{Key: v.Key, Actual: v.Actual, Expected: v.Expected, Unit: c.Unit, Telemetry: c.Signal == domain.SignalTelemetry})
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

	tr := rule.Definition.Trigger
	if kind == TransitionClear {

		if rule.Definition.Recovery != nil {
			tr = *rule.Definition.Recovery
		}
	}
	o := in.c.Scene
	if o == nil {
		o = observation("", in.res.Reasons, ep.SubjectID, tr, in.c.ObservedAt)
	}
	return alarms.AlarmMail(rule.Name, ep.SubjectID, ep.Level, kind == TransitionClear, o, m, in.c.ObservedAt, in.now, now)
}
