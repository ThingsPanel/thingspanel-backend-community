package app

import shared "github.com/ThingsPanel/thingspanel-common-components/pkg/devicemanagement/thingmodel/app"

type Service = shared.Service

var (
	New               = shared.New
	ChecksumResources = shared.ChecksumResources
	cloneResources    = shared.CloneResources
	cloneRecord       = shared.CloneRecord
	clonePublication  = shared.ClonePublication
	sameModel         = shared.SameModel
	emptyResources    = shared.EmptyResources
)
