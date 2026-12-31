package domain

import (
	"github.com/ThingsPanel/thingspanel-common-components/pkg/sceneautomation/rules"
)

type ScheduleKind = rules.ScheduleKind
type MisfirePolicy = rules.MisfirePolicy
type ScheduleSpec = rules.ScheduleSpec
type Cron = rules.Cron
type MissedOutcome = rules.MissedOutcome

const MisfireGrace = rules.MisfireGrace
const ScheduleOnce = rules.ScheduleOnce
const ScheduleCron = rules.ScheduleCron
const MisfireSkip = rules.MisfireSkip
const MisfireRunOnce = rules.MisfireRunOnce

func ParseCron(expr string) (*Cron, error) { return rules.ParseCron(expr) }
