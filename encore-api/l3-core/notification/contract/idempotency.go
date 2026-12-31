package contract

import (
	"github.com/ThingsPanel/thingspanel-common-components/pkg/alarmnotification/delivery/wire"
)

type UpdateReplayRecord = wire.UpdateReplayRecord
type UpdateDecision = wire.UpdateDecision

const UpdateApply = wire.UpdateApply
const UpdateReplay = wire.UpdateReplay
const UpdateIdempotencyConflict = wire.UpdateIdempotencyConflict
const UpdateVersionConflict = wire.UpdateVersionConflict

func DecideUpdate(existing *UpdateReplayRecord, requestDigest string, expectedVersion, currentVersion int64) UpdateDecision {
	return wire.DecideUpdate(existing, requestDigest, expectedVersion, currentVersion)
}
