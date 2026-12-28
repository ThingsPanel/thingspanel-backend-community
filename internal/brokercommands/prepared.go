package brokercommands

import (
	"bytes"
	"encoding/json"
	"project/internal/brokerroute"
	downlink "project/internal/downlink/message"
)

// PreparedCommand freezes the resolved downlink and encoded protocol bytes at
// acceptance time so later script/cache changes cannot reinterpret the intent.
type PreparedCommand struct {
	TransportRoute      *brokerroute.Snapshot  `json:"transport_route,omitempty"`
	Message             downlink.Message       `json:"message"`
	Encoded             []byte                 `json:"encoded"`
	ConfigurationSHA256 string                 `json:"configuration_sha256"`
	MappingVersion      string                 `json:"mapping_version,omitempty"`
	NativeAutomation    *NativeAutomationProof `json:"native_automation,omitempty"`
}

type NativeAutomationProof struct {
	DeploymentID string `json:"deployment_id"`
	Scope        string `json:"scope"`
	Generation   int64  `json:"generation"`
}

// Reject obsolete routing instructions instead of silently retargeting queued work.
func (p *PreparedCommand) UnmarshalJSON(data []byte) error {
	type wire PreparedCommand
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	return decoder.Decode((*wire)(p))
}
