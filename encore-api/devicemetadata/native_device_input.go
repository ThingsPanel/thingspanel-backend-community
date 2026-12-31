package devicemetadata

import "github.com/ThingsPanel/thingspanel-common-components/pkg/devicemanagement"

type NativeDeviceField[T any] = devicemanagement.NativeDeviceField[T]
type NativeCreateDeviceInput = devicemanagement.NativeCreateDeviceInput
type NativeUpdateDeviceInput = devicemanagement.NativeUpdateDeviceInput

const maxDeviceJSONBytes = devicemanagement.MaxDeviceJSONBytes

func nonNull[T any](f NativeDeviceField[T]) bool { return devicemanagement.NonNull(f) }

var (
	deviceLabelKeyPattern = devicemanagement.DeviceLabelKeyPattern
	strictJSONObject      = devicemanagement.StrictJSONObject
	rejectUnknown         = devicemanagement.RejectUnknown
	setOf                 = devicemanagement.SetOf
	invalid               = devicemanagement.Invalid
	invalidStructure      = devicemanagement.InvalidStructure
	cloneRaw              = devicemanagement.CloneRaw
	requiredString        = devicemanagement.RequiredString
	requiredDeviceNumber  = devicemanagement.RequiredDeviceNumber
	requiredEnum          = devicemanagement.RequiredEnum
	decodeString          = devicemanagement.DecodeString
	checkText             = devicemanagement.CheckText
	decodeFieldString     = devicemanagement.DecodeFieldString
	decodeNullableString  = devicemanagement.DecodeNullableString
	decodeNullableJSON    = devicemanagement.DecodeNullableJSON
	decodeStringArray     = devicemanagement.DecodeStringArray
	validateJSONMap       = devicemanagement.ValidateJSONMap
	validateDirectAccess  = devicemanagement.ValidateDirectAccess
	ensureEOF             = devicemanagement.EnsureEOF
)

func DecodeNativeCreateDevice(data []byte) (NativeCreateDeviceInput, error) {
	return devicemanagement.DecodeNativeCreateDevice(data)
}
func DecodeNativeUpdateDevice(data []byte) (NativeUpdateDeviceInput, error) {
	return devicemanagement.DecodeNativeUpdateDevice(data)
}
