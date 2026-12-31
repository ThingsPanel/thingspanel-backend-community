package service

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/ThingsPanel/thingspanel-common-components/pkg/deviceevidence"

	"project/internal/brokercontract"
	"project/internal/brokersemantic"
	"project/internal/brokerstate"
	"project/pkg/global"
	"project/pkg/utils"
)

var (
	ErrTelemetryEvidenceInvalid     = deviceevidence.ErrInvalid
	ErrTelemetryEvidenceUnsupported = deviceevidence.ErrUnsupported
	ErrTelemetryEvidenceUnavailable = deviceevidence.ErrUnavailable
)

type TelemetryEvidenceRequest = deviceevidence.Request
type TelemetryMetricDefinition = deviceevidence.Metric
type TelemetryEvidencePoint = deviceevidence.Point

type TelemetryEvidence struct {
	DeviceID     string                   `json:"device_id"`
	TenantID     string                   `json:"tenant_id"`
	SemanticPins brokersemantic.Pins      `json:"semantic_pins"`
	State        brokerstate.Evidence     `json:"state"`
	Start        time.Time                `json:"start"`
	End          time.Time                `json:"end"`
	WindowBasis  string                   `json:"window_basis"`
	Items        []TelemetryEvidencePoint `json:"items"`
	Truncated    bool                     `json:"truncated"`
}

// BrokerTelemetryEvidence reuses the authenticated semantic evidence path once,
// then returns only telemetry receipts accepted by the trusted batch writer.
func (d *Device) BrokerTelemetryEvidence(ctx context.Context, claims *utils.UserClaims, sessionToken, deviceID string, req TelemetryEvidenceRequest) (TelemetryEvidence, error) {
	if ctx == nil || claims == nil || strings.TrimSpace(deviceID) == "" || global.DB == nil {
		return TelemetryEvidence{}, ErrBrokerSemanticUnauthorized
	}
	if err := validateTelemetryEvidenceRequest(req); err != nil {
		return TelemetryEvidence{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	semanticEvidence, err := d.BrokerSemanticEvidence(ctx, claims, sessionToken, deviceID)
	if err != nil {
		return TelemetryEvidence{}, err
	}
	items, truncated, err := deviceevidence.Query(ctx, global.DB, claims.TenantID, deviceID, req, semanticEvidence.Description.Model, brokercontract.ValidateUniqueJSON)
	if err != nil {
		return TelemetryEvidence{}, err
	}
	return TelemetryEvidence{
		DeviceID: deviceID, TenantID: claims.TenantID, SemanticPins: semanticEvidence.Description.Pins,
		State: semanticEvidence.State, Start: req.Start.UTC(), End: req.End.UTC(),
		WindowBasis: "observed_at", Items: items, Truncated: truncated,
	}, nil
}

func validateTelemetryEvidenceRequest(req TelemetryEvidenceRequest) error {
	return deviceevidence.Validate(req)
}

func ValidateTelemetryEvidenceRequest(req TelemetryEvidenceRequest) error {
	return deviceevidence.Validate(req)
}

func telemetryMetricDefinitions(description brokersemantic.Description, requested []string) (map[string]TelemetryMetricDefinition, error) {
	return deviceevidence.Definitions(description.Model, requested, brokercontract.ValidateUniqueJSON)
}

func telemetryValueMatches(kind string, raw json.RawMessage) bool {
	return deviceevidence.ValueMatches(kind, raw)
}
