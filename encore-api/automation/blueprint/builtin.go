package blueprint

import (
	"strings"
	"time"

	"encore.app/automation/domain"
)

// Existing template instances carry their own definition and origin. Only
// automation templates are available for new installations.
func init() {
	register(motionLightOffV1())
}

const keyMotionLightOff = "motion_then_light_off"

func motionLightOffV1() *Blueprint {
	return &Blueprint{
		Key: keyMotionLightOff, Version: 1,
		Name:     "有人后延时关灯",
		Summary:  "检测到有人就把灯打开，保持一段时间后自动关闭；期间再次检测到有人会重新计时。",
		Guidance: "人感和灯需要在同一台设备上（例如带人感的多键开关）。这是动作流程，不产生告警；用「重新计时」模式，所以持续有人不会让灯中途熄灭。",
		Params: []Param{
			{Key: "device", Label: "设备", Type: ParamDevice, Required: true,
				Description: "同时提供人感和灯控的设备"},
			{Key: "motion_metric", Label: "人感标识符", Type: ParamText, Required: true, Default: "motion",
				Capability:  &Capability{Kind: "telemetry"},
				Description: "设备上报「有人」用的字段名"},
			{Key: "motion_value", Label: "有人的值", Type: ParamText, Required: true, Default: "1",
				Description: "设备上报什么值代表检测到有人"},
			{Key: "light_metric", Label: "灯控标识符", Type: ParamText, Required: true, Default: "power",
				Capability:  &Capability{Kind: "attribute"},
				Description: "控制灯开关的可写属性标识符"},
			{Key: "on_value", Label: "开灯的值", Type: ParamText, Required: true, Default: "1",
				Description: "写入什么值表示开灯"},
			{Key: "off_value", Label: "关灯的值", Type: ParamText, Required: true, Default: "0",
				Description: "写入什么值表示关灯"},
			{Key: "hold", Label: "保持时长", Type: ParamDuration, Required: true, Default: "5m",
				Description: "最后一次检测到有人之后，灯再亮这么久"},
		},
		build: buildMotionLightOff,
	}
}

// buildMotionLightOff produces an action flow, not an alarm.
//
// The run mode is "restart" on purpose. With the default "single" mode, a second
// person walking in while the countdown is running would be refused as a
// concurrent trigger, and the light would still go out at the original deadline
// while somebody is standing in the room. Restarting is what "延时关灯" means.
func buildMotionLightOff(v Values) (*domain.Definition, []Issue) {
	hold := durOf(v["hold"])
	return &domain.Definition{
		Kind:  domain.KindAutomation,
		Mode:  domain.ModeRestart,
		Scope: domain.ScopeDevice,
		Trigger: domain.Trigger{
			Groups: []domain.Group{{ID: "motion", Conditions: []domain.Condition{{
				Source: "self", Signal: domain.SignalTelemetry, Key: v["motion_metric"],
				Operator: domain.OpEq, Value: v["motion_value"],
			}}}},
		},
		Freshness: freshnessFor(hold),
		Targets:   domain.TargetSpec{DeviceIDs: []string{v["device"]}},
		Steps: []domain.Step{
			{Kind: domain.StepAction, DeviceRef: "target", Action: "attribute",
				Identifier: v["light_metric"], Value: v["on_value"]},
			{Kind: domain.StepWait, Wait: domain.Duration(hold)},
			{Kind: domain.StepAction, DeviceRef: "target", Action: "attribute",
				Identifier: v["light_metric"], Value: v["off_value"]},
		},
	}, nil
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

func durOf(v string) time.Duration {
	if strings.TrimSpace(v) == "" {
		return 0
	}
	d, err := time.ParseDuration(strings.TrimSpace(v))
	if err != nil {
		return 0
	}
	return d
}

// freshnessFor ties the trust window to the declared wait.
//
// This is the A08 lesson applied to templates: a window shorter than the wait
// makes the wait impossible to complete, because the evidence goes stale before
// the condition has been true long enough. Ten minutes of slack on top of the
// wait covers a normal reporting interval without turning "yesterday's reading"
// into current evidence.
func freshnessFor(wait time.Duration) domain.Freshness {
	window := wait + 10*time.Minute
	if window < 5*time.Minute {
		window = 5 * time.Minute
	}
	if window > 24*time.Hour {
		window = 24 * time.Hour
	}
	return domain.Freshness{
		MaxAge: domain.Duration(window),
		MaxGap: domain.Duration(window),
	}
}
