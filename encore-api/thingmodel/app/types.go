package app

import shared "github.com/ThingsPanel/thingspanel-common-components/pkg/devicemanagement/thingmodel/app"

type (
	Record            = shared.Record
	Result            = shared.Result
	ResourceProfile   = shared.ResourceProfile
	ResourcesDocument = shared.ResourcesDocument
	ResourcesRecord   = shared.ResourcesRecord
	ReceiptScope      = shared.ReceiptScope
	Publication       = shared.Publication
	Audit             = shared.Audit
	Event             = shared.Event
	Transaction       = shared.Transaction
	Repository        = shared.Repository
	IDGenerator       = shared.IDGenerator
)

var (
	ErrNotFound = shared.ErrNotFound
	ErrConflict = shared.ErrConflict
	ErrInvalid  = shared.ErrInvalid
	ErrArchived = shared.ErrArchived
)
