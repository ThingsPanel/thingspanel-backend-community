package thingmodel

import (
	"context"

	"github.com/ThingsPanel/thingspanel-common-components/pkg/devicemanagement/thingmodel/app"
	"github.com/ThingsPanel/thingspanel-common-components/pkg/devicemanagement/thingmodel/store"
)

var validReceiptScope = store.ValidReceiptScope
var receiptLockIdentity = store.ReceiptLockIdentity

func (postgresRepository) QueryReceipt(ctx context.Context, q app.ReceiptQuery) (app.ReceiptObservation, error) {
	return modelStore().QueryReceipt(ctx, q)
}
