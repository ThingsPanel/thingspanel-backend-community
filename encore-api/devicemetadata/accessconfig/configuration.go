package accessconfig

import shared "github.com/ThingsPanel/thingspanel-common-components/pkg/devicemanagement/accessconfig"

type (
	Configuration         = shared.Configuration
	AccessConfiguration   = shared.AccessConfiguration
	CredentialPolicy      = shared.CredentialPolicy
	OnlinePolicy          = shared.OnlinePolicy
	TopicMapping          = shared.TopicMapping
	ProcessingScript      = shared.ProcessingScript
	CustomFieldDefinition = shared.CustomFieldDefinition
	EnumValue             = shared.EnumValue
	ExternalValidator     = shared.ExternalValidator
)

var (
	DecodeConfiguration = shared.DecodeConfiguration
	validateDefault     = shared.ValidateDefault
	rawNullableString   = shared.RawNullableString
)
