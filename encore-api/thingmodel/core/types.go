package core

import shared "github.com/ThingsPanel/thingspanel-common-components/pkg/devicemanagement/thingmodel/core"

type (
	ModelID         = shared.ModelID
	TenantID        = shared.TenantID
	SnapshotID      = shared.SnapshotID
	Principal       = shared.Principal
	Capability      = shared.Capability
	I18nString      = shared.I18nString
	Model           = shared.Model
	FieldKind       = shared.FieldKind
	Access          = shared.Access
	Field           = shared.Field
	ScalarKind      = shared.ScalarKind
	ValueType       = shared.ValueType
	ValueConstraint = shared.ValueConstraint
	EnumValue       = shared.EnumValue
	Parameters      = shared.Parameters
	Parameter       = shared.Parameter
	Snapshot        = shared.Snapshot
	ValidationIssue = shared.ValidationIssue
)

const (
	ParametersVersion = shared.ParametersVersion
	CapabilityRead    = shared.CapabilityRead
	CapabilityWrite   = shared.CapabilityWrite
	CapabilityPublish = shared.CapabilityPublish
	CapabilityDelete  = shared.CapabilityDelete
	CapabilityBind    = shared.CapabilityBind
	FieldTelemetry    = shared.FieldTelemetry
	FieldAttribute    = shared.FieldAttribute
	FieldEvent        = shared.FieldEvent
	FieldCommand      = shared.FieldCommand
	ScalarInt         = shared.ScalarInt
	ScalarFloat       = shared.ScalarFloat
	ScalarNumber      = shared.ScalarNumber
	ScalarBool        = shared.ScalarBool
	ScalarString      = shared.ScalarString
	ScalarEnum        = shared.ScalarEnum
)
