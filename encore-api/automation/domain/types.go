package domain

import (
	"github.com/ThingsPanel/thingspanel-common-components/pkg/sceneautomation/rules"
	"time"
)

type RuleKind = rules.RuleKind
type RunMode = rules.RunMode
type ScopeKind = rules.ScopeKind
type SignalKind = rules.SignalKind
type Verdict = rules.Verdict
type Duration = rules.Duration
type AlarmSource = rules.AlarmSource
type Condition = rules.Condition
type EventMatch = rules.EventMatch
type EventField = rules.EventField
type FreshnessMode = rules.FreshnessMode
type Freshness = rules.Freshness
type TriggerScope = rules.TriggerScope
type StepKind = rules.StepKind
type QueueRule = rules.QueueRule
type ParallelRule = rules.ParallelRule
type Budget = rules.Budget
type Quality = rules.Quality
type Sample = rules.Sample
type Reason = rules.Reason
type CompareError = rules.CompareError
type LeafResult = rules.LeafResult
type GroupResult = rules.GroupResult
type Result = rules.Result
type EvalContext = rules.EvalContext

const KindAutomation = rules.KindAutomation
const KindScene = rules.KindScene
const KindAlarm = rules.KindAlarm
const ModeSingle = rules.ModeSingle
const ModeRestart = rules.ModeRestart
const ModeQueued = rules.ModeQueued
const ModeParallel = rules.ModeParallel
const ScopeDevice = rules.ScopeDevice
const ScopeRule = rules.ScopeRule
const SignalTelemetry = rules.SignalTelemetry
const SignalAttribute = rules.SignalAttribute
const SignalEvent = rules.SignalEvent
const SignalStatus = rules.SignalStatus
const SignalAlarm = rules.SignalAlarm
const VerdictTrue = rules.VerdictTrue
const VerdictFalse = rules.VerdictFalse
const VerdictUnknown = rules.VerdictUnknown
const VerdictError = rules.VerdictError
const AlarmSourceDetector = rules.AlarmSourceDetector
const AlarmSourceEvent = rules.AlarmSourceEvent
const FreshnessPeriodic = rules.FreshnessPeriodic
const FreshnessOnChange = rules.FreshnessOnChange
const StepAction = rules.StepAction
const StepWait = rules.StepWait
const StepAlarm = rules.StepAlarm
const StepNotify = rules.StepNotify
const StepBranch = rules.StepBranch
const StepActivateScene = rules.StepActivateScene
const QualityGood = rules.QualityGood
const QualityStale = rules.QualityStale
const QualityUnknown = rules.QualityUnknown
const OpEq = rules.OpEq
const OpNeq = rules.OpNeq
const OpGt = rules.OpGt
const OpLt = rules.OpLt
const OpGte = rules.OpGte
const OpLte = rules.OpLte
const OpBetween = rules.OpBetween
const OpIn = rules.OpIn
const OpExists = rules.OpExists

type Trigger = rules.Trigger[TimeWindow]
type Group = rules.Group[TimeWindow]

var ValidOperators = rules.ValidOperators
var StepImplementations = rules.StepImplementations

func SupportsStepKind(k StepKind) bool                  { return rules.SupportsStepKind(k) }
func DefaultBudget() Budget                             { return rules.DefaultBudget() }
func DefinitionHash(d Definition) string                { return rules.DefinitionHash(d) }
func Evaluate(t Trigger, ctx EvalContext) Result        { return rules.Evaluate(t, ctx) }
func matchEventParams(c Condition, s Sample) LeafResult { return rules.MatchEventParams(c, s) }
func truthy(v any) bool                                 { return rules.Truthy(v) }

// Definition is the immutable, versioned body of a rule revision.
type Definition struct {
	Kind  RuleKind  `json:"kind"`
	Mode  RunMode   `json:"mode"`
	Scope ScopeKind `json:"scope"`
	// Description is the free text the old console let people write next to a
	// scene or an automation ("阀门检修时关掉"). It carries no behaviour, but
	// dropping it on the way into the new model would lose the only place a
	// customer explains why a rule exists, so it lives in the definition and is
	// echoed back unchanged.
	Description string  `json:"description,omitempty"`
	Trigger     Trigger `json:"trigger"`
	// TriggerScope limits the event subjects, independently of action Targets.
	// Nil preserves existing cross-device rules. An explicit empty scope is invalid.
	TriggerScope *TriggerScope `json:"trigger_scope,omitempty"`
	Recovery     *Trigger      `json:"recovery,omitempty"`
	Freshness    Freshness     `json:"freshness"`
	Targets      TargetSpec    `json:"targets"`
	Steps        []Step        `json:"steps"`
	Queue        *QueueRule    `json:"queue,omitempty"`
	Parallel     *ParallelRule `json:"parallel,omitempty"`
	Budget       Budget        `json:"budget"`
	// Params declares the slots this body exposes to a device binding. A rule
	// with no params is a fixed rule; a rule with params is a template rule
	// that a device (or a device template) may fill in differently. The body
	// itself stays one row — the per-device value is a small binding row, not a
	// copied rule.
	Params []Param `json:"params,omitempty"`

	// Alarm is present only on kind=alarm_policy. It declares the stable
	// business key and which intake channels may qualify this policy, which is
	// what lets one editable policy be fed by the internal detector and by an
	// authorised event source without either channel being able to impersonate
	// the other.
	Alarm *AlarmSpec `json:"alarm,omitempty"`
}

// AlarmSpec is the alarm owner's part of a policy.
type AlarmSpec struct {
	// Key is the stable business key of the policy. The active alarm identity is
	// (tenant, key, subject, dimension), so re-publishing a policy — or
	// migrating a legacy alarm_config whose new rule id differs — keeps the same
	// active alarm instead of opening a second one. Empty means "use the rule
	// id", which is what every policy created before this field existed does.
	Key string `json:"key,omitempty"`

	// Sources lists the channels allowed to qualify this policy. Empty is
	// rejected: an alarm nobody can qualify is not an alarm.
	Sources []AlarmSource `json:"sources"`

	// AllowedSources names the caller identities allowed to use the event
	// channel ("scene:abc", "automation", "tpctl"). Required when Sources
	// contains event, forbidden otherwise — declaring a whitelist for a channel
	// that is closed would be a lie the operator would trust.
	AllowedSources []string `json:"allowed_sources,omitempty"`

	// Level is the legacy alarm grade H/M/L, kept so existing lists and filters
	// keep working.
	Level string `json:"level,omitempty"`

	// Dimension separates several alarms of the same subject under one policy
	// (per channel, per phase). Empty is the legacy single-alarm behaviour.
	Dimension string `json:"dimension,omitempty"`

	// NotifyPolicyID is the notification group an alarm transition notifies.
	//
	// The intent is written in the same transaction as the transition, so an alarm
	// that exists always has its message queued, and a message never exists for an
	// alarm that was rolled back. Empty means "raise the alarm, notify nobody",
	// which is a legitimate configuration.
	NotifyPolicyID   string `json:"notify_policy_id,omitempty"`
	NotifyUseDefault bool   `json:"notify_use_default,omitempty"`
	// Detect unmigrated rules so they cannot silently fall back to another policy.
	NotifyAliasID string `json:"notify_alias_id,omitempty"`
}

// Allows reports whether a channel may qualify this policy.
func (a *AlarmSpec) Allows(s AlarmSource) bool {
	if a == nil {
		return false
	}
	for _, x := range a.Sources {
		if x == s {
			return true
		}
	}
	return false
}

// SourceAllowed reports whether a named caller may use the event channel.
func (a *AlarmSpec) SourceAllowed(name string) bool {
	if a == nil || name == "" {
		return false
	}
	for _, x := range a.AllowedSources {
		if x == name {
			return true
		}
	}
	return false
}

// TargetSpec is resolved to a frozen snapshot when a run is accepted.
type TargetSpec struct {
	DeviceIDs          []string `json:"device_ids,omitempty"`
	DeviceConfigIDs    []string `json:"device_config_ids,omitempty"`
	AreaIDs            []string `json:"area_ids,omitempty"`
	IncludeSubAreas    bool     `json:"include_sub_areas,omitempty"`
	Labels             []string `json:"labels,omitempty"`
	LabelMatch         string   `json:"label_match,omitempty"` // and | or
	DeviceTypes        []string `json:"device_types,omitempty"`
	RequiredCapability string   `json:"required_capability,omitempty"`
	// MaxTargets retains the wire name for the per-batch device count.
	MaxTargets int `json:"max_targets,omitempty"`
}

// Step is one finite action in a run.
type Step struct {
	Kind                 StepKind `json:"kind"`
	DeviceRef            string   `json:"device_ref,omitempty"` // target | self | explicit id
	Action               string   `json:"action,omitempty"`     // telemetry | attribute | command
	Identifier           string   `json:"identifier,omitempty"`
	Value                string   `json:"value,omitempty"`
	Wait                 Duration `json:"wait,omitempty"`
	AlarmPolicyID        string   `json:"alarm_policy_id,omitempty"`
	NotificationPolicyID string   `json:"notification_policy_id,omitempty"`
	ContinueOnFailure    bool     `json:"continue_on_failure,omitempty"`
	Then                 []Step   `json:"then,omitempty"` // finite if/else branch
	Else                 []Step   `json:"else,omitempty"`
	Condition            *Group   `json:"condition,omitempty"`
	// Guard is re-evaluated immediately before this step runs. It exists because
	// "check something first" is not the same decision as "if X then Y else Z":
	// a branch picks a path, a guard decides whether this particular action may
	// happen at all. Without it, customers express interlocks as a branch plus
	// "continue on failure", which is exactly the switch that hides a refusal.
	Guard *Group `json:"guard,omitempty"`
}

// Normalize fills omitted fields with the documented defaults. It does not
// invent values for fields that must be explicit (operators, keys).
func (d *Definition) Normalize() {
	if d.Kind == "" {
		d.Kind = KindAutomation
	}
	if d.Mode == "" {
		d.Mode = ModeSingle
	}
	if d.Scope == "" {
		d.Scope = ScopeDevice
	}
	if d.Freshness.MaxAge == 0 {
		d.Freshness.MaxAge = Duration(90 * time.Second)
	}
	if d.Freshness.MaxGap == 0 {
		d.Freshness.MaxGap = Duration(90 * time.Second)
	}
	def := DefaultBudget()
	if d.Budget.MaxSteps == 0 {
		d.Budget.MaxSteps = def.MaxSteps
	}
	if d.Budget.MaxDepth == 0 {
		d.Budget.MaxDepth = def.MaxDepth
	}
	if d.Budget.MaxRunDuration == 0 {
		d.Budget.MaxRunDuration = def.MaxRunDuration
	}
	if d.Budget.MaxAttempts == 0 {
		d.Budget.MaxAttempts = def.MaxAttempts
	}
	if d.Budget.ActionTimeout == 0 {
		d.Budget.ActionTimeout = def.ActionTimeout
	}
	if d.Mode == ModeQueued && d.Queue == nil {
		d.Queue = &QueueRule{TTL: Duration(2 * time.Minute), MaxDepth: 10}
	}
	if d.Mode == ModeParallel && d.Parallel == nil {
		d.Parallel = &ParallelRule{MaxConcurrent: 4, TTL: Duration(5 * time.Minute)}
	}
	if d.Targets.MaxTargets == 0 {
		d.Targets.MaxTargets = 200
	}
	// An alarm policy that says nothing about its intake is detector-only. That
	// is the most restrictive reading, and it is the one that cannot be abused:
	// the event channel — the only one an outside caller can reach — always has
	// to be declared, together with the callers allowed to use it. Defaulting the
	// other way would quietly open a channel that the operator never asked for.
	if d.Kind == KindAlarm && d.Alarm == nil {
		d.Alarm = &AlarmSpec{Sources: []AlarmSource{AlarmSourceDetector}}
	}
}
