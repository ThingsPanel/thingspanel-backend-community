package downlink

import "project/internal/downlink/message"

// Keep the existing Go and wire types shared with command admission.
type Message = message.Message
type MessageType = message.MessageType

const (
	MessageTypeCommand      = message.MessageTypeCommand
	MessageTypeAttributeSet = message.MessageTypeAttributeSet
	MessageTypeAttributeGet = message.MessageTypeAttributeGet
	MessageTypeTelemetry    = message.MessageTypeTelemetry
)
