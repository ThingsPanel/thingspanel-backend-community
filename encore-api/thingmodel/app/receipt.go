package app

import shared "github.com/ThingsPanel/thingspanel-common-components/pkg/devicemanagement/thingmodel/app"

type (
	ReceiptQuery       = shared.ReceiptQuery
	ReceiptObservation = shared.ReceiptObservation
	ReceiptReader      = shared.ReceiptReader
)

const (
	ReceiptConfirmed   = shared.ReceiptConfirmed
	ReceiptNotObserved = shared.ReceiptNotObserved
	ReceiptExpired     = shared.ReceiptExpired
)

var (
	ReadReceipt       = shared.ReadReceipt
	ReceiptCapability = shared.ReceiptCapability
)
