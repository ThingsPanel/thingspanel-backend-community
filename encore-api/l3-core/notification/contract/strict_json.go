package contract

import (
	"github.com/ThingsPanel/thingspanel-common-components/pkg/alarmnotification/delivery/wire"
)

func DecodeStrictJSON(data []byte, dst any) error { return wire.DecodeStrictJSON(data, dst) }
