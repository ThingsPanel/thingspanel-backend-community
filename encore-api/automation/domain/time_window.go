package domain

import (
	"github.com/ThingsPanel/thingspanel-common-components/pkg/sceneautomation/rules"
	"time"
)

type TimeWindow rules.TimeWindow

func (w TimeWindow) valid() bool                 { return rules.TimeWindow(w).Valid() }
func (w TimeWindow) contains(now time.Time) bool { return w.Contains(now) }
func (w TimeWindow) Contains(now time.Time) bool { return rules.TimeWindow(w).Contains(now) }

func (w TimeWindow) Valid() bool { return w.valid() }
