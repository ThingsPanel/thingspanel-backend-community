package executor

import shared "github.com/ThingsPanel/thingspanel-common-components/pkg/sceneautomation/executor"

type Engine = shared.Engine
type Capability = shared.Capability
type Scope = shared.Scope
type Contract = shared.Contract
type Issue = shared.Issue
type Envelope = shared.Envelope
type Registration = shared.Registration
type VerdictMode = shared.VerdictMode
type Verdict = shared.Verdict
type PolicyRef = shared.PolicyRef
type Intent = shared.Intent
type RuleRef = shared.RuleRef

const EngineNodeRed = shared.EngineNodeRed
const EngineFlink = shared.EngineFlink
const EngineGeneric = shared.EngineGeneric
const CapabilityActionIntent = shared.CapabilityActionIntent
const CapabilityAlarmVerdict = shared.CapabilityAlarmVerdict
const ModeRaw = shared.ModeRaw
const ModeQualified = shared.ModeQualified

func HasBlocking(issues []Issue) bool { return shared.HasBlocking(issues) }
