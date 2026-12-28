package mqttadapter

import (
	"errors"
	"project/internal/brokercommands"
	bc "project/internal/brokercontract"
	"project/pkg/global"
	"strings"
)

func (a *Adapter) commandResponseScope(tenant, transport, id string, epoch uint64) (string, error) {
	row, err := brokercommands.New(global.DB).GetScoped(a.adapterContext(), tenant, id)
	if err == nil {
		if ((strings.HasPrefix(row.Intent, "expected.") && row.Intent != "expected.command") || strings.HasPrefix(row.Intent, "control.")) || row.TargetDeviceID != transport || row.RouteEpoch <= 0 || uint64(row.RouteEpoch) != epoch {
			return "", bc.ErrUnauthorized
		}
		return row.DeviceID, nil
	}
	if !errors.Is(err, brokercommands.ErrNotFound) {
		return "", err
	}
	return "", bc.ErrUnauthorized
}
