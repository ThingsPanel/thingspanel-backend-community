package domain

import (
	"github.com/ThingsPanel/thingspanel-common-components/pkg/sceneautomation/rules"
	"reflect"
)

type Issue = rules.Issue
type ValidationError = rules.ValidationError

func stepFields(s Step) rules.StepFields[TimeWindow, Step] {
	return rules.StepFields[TimeWindow, Step]{Kind: s.Kind, Action: s.Action, Identifier: s.Identifier, Value: s.Value, Wait: s.Wait,
		AlarmPolicyID: s.AlarmPolicyID, NotificationPolicyID: s.NotificationPolicyID, Condition: s.Condition, Guard: s.Guard, Then: s.Then, Else: s.Else}
}
func validation(d *Definition) rules.Validation[TimeWindow, Step] {
	v := rules.Validation[TimeWindow, Step]{Kind: d.Kind, Mode: d.Mode, Scope: d.Scope, Trigger: d.Trigger, TriggerScope: d.TriggerScope,
		Recovery: d.Recovery, Freshness: d.Freshness, Targets: rules.TargetSpec(d.Targets), Steps: d.Steps, Queue: d.Queue, Parallel: d.Parallel, Budget: d.Budget, Step: stepFields,
		CheckParams: func(add func(string, string, string)) { validateParams(d, add) }}
	if a := d.Alarm; a != nil {
		v.Alarm = &rules.AlarmFields{Key: a.Key, Level: a.Level, Dimension: a.Dimension, Sources: a.Sources, AllowedSources: a.AllowedSources, NotifyPolicyID: a.NotifyPolicyID, NotifyUseDefault: a.NotifyUseDefault, NotifyAliasID: a.NotifyAliasID}
	}
	return v
}

func Validate(d *Definition) error {
	d.Normalize()
	return validation(d).Validate(rules.WritePolicy{TargetLimitMessage: "每批设备数必须在 1..1000 之间"})
}

// ValidateForWrite checks every user-authored definition, including previews
// and imports. Stored detectors must keep their original scope and lifecycle:
// converting them to event policies would silently stop existing alarms.
func ValidateForWrite(d, previous *Definition) error {
	d.Normalize()
	if d.Kind == KindAlarm {
		refuse := func(field, code, message string) error {
			return &ValidationError{Issues: []Issue{{Field: field, Code: code, Message: message}}}
		}
		if previous != nil && previous.Kind == KindAlarm {
			before := *previous
			before.Normalize()
			if !reflect.DeepEqual(alarmBehavior(before), alarmBehavior(*d)) {
				return refuse("alarm", "alarm_behavior_locked", "告警仅可修改基本信息、级别和通知。设备和判断条件请在自动化中配置")
			}
		} else if !validation(d).EventOnlyAlarm() || hasAlarmConditions(d) {
			return refuse("alarm", "event_alarm_required", "告警只能接收事件。请在自动化中选择设备、配置条件并添加触发告警动作")
		}
	}
	return Validate(d)
}

// Strip only fields owned by the alarm dialog. Copy the spec before changing
// it so validation never changes the caller's rule or the stored snapshot.
func alarmBehavior(d Definition) Definition {
	d.Description = ""
	a := *d.Alarm
	a.Level, a.NotifyPolicyID, a.NotifyAliasID, a.NotifyUseDefault = "", "", "", false
	d.Alarm = &a
	return d
}

func hasAlarmConditions(d *Definition) bool {
	t := d.Targets
	return len(d.Trigger.Groups) != 0 || d.Trigger.For != 0 || d.TriggerScope != nil ||
		d.Recovery != nil || len(d.Steps) != 0 || len(d.Params) != 0 ||
		d.Freshness.NoData != 0 || d.Freshness.Heartbeat != 0 ||
		len(t.DeviceIDs)+len(t.DeviceConfigIDs)+len(t.AreaIDs)+len(t.Labels)+len(t.DeviceTypes) != 0 ||
		t.RequiredCapability != "" || t.IncludeSubAreas || t.LabelMatch != ""
}

// NeedsNotificationSelection guards disabled rules that could not be migrated.
// Enabling a rule does not otherwise revalidate or rewrite its definition.
func (d Definition) NeedsNotificationSelection() bool {
	if d.Alarm != nil && d.Alarm.NotifyAliasID != "" {
		return true
	}
	var missing func([]Step) bool
	missing = func(steps []Step) bool {
		for _, s := range steps {
			if s.Kind == StepNotify && s.NotificationPolicyID == "" || missing(s.Then) || missing(s.Else) {
				return true
			}
		}
		return false
	}
	return missing(d.Steps)
}

func CountSteps(steps []Step) int {
	return (rules.Validation[TimeWindow, Step]{Step: stepFields}).CountSteps(steps)
}
