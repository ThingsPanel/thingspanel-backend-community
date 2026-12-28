package service

import (
	"encoding/json"
	"time"

	"gorm.io/gorm"
	bc "project/internal/brokercontract"
	"project/internal/brokerdelegate"
	"project/internal/brokerroute"
	"project/internal/model"
)

type automationEffect struct {
	ID, ReceiptID, TenantID, DeviceID, State string
	Payload                                  []byte
	CreatedAt                                time.Time
	Attempts                                 int
}

func (automationEffect) TableName() string { return "broker_ingress_effects" }

// Receipt references apply only to unmodified direct telemetry. They must
// never resolve through a gateway, a foreign tenant, or a different stream.
type automationSource struct {
	DeviceID   string
	RouteEpoch uint64
	Stream     string
	Payload    []byte
}

func (t *automationTrigger) resolve(source automationSource, device string) bool {
	if !t.ReceiptValues {
		return true
	}
	if t.Type != model.TRIGGER_PARAM_TYPE_TEL || t.Delegation != nil || t.Values != nil || source.Stream != "telemetry_sample" || source.DeviceID != device {
		return false
	}
	return json.Unmarshal(source.Payload, &t.Values) == nil && len(t.Values) > 0
}

type automationTrigger struct {
	ReceiptValues bool                   `json:"receipt_values,omitempty"`
	Delegation    *bc.Delegation         `json:"delegated_route,omitempty"`
	Type          string                 `json:"trigger_param_type"`
	Values        map[string]interface{} `json:"trigger_values"`
	Cell          string                 `json:"broker_cell"`
	Epoch         uint64                 `json:"route_epoch"`
}

func lockAutomationDelegation(tx *gorm.DB, effect automationEffect) error {
	var fields map[string]json.RawMessage
	if json.Unmarshal(effect.Payload, &fields) != nil {
		return nil
	} // existing decoder owns malformed triggers
	raw, ok := fields["delegated_route"]
	if !ok {
		return nil
	}
	var proof bc.Delegation
	if json.Unmarshal(raw, &proof) != nil || proof.Validate() != nil {
		return brokerroute.ErrFenced
	}
	return brokerdelegate.Lock(tx, effect.TenantID, &proof, false)
}
