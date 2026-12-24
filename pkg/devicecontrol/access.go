// Package devicecontrol exposes the existing broker domain to native services
// without importing HTTP handlers, application globals or background workers.
package devicecontrol

import (
	"context"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
	"project/internal/brokeraitools"
	"project/internal/brokersemantic"
	"project/internal/brokerstate"
)

type Subject = brokeraitools.Subject
type Issued = brokeraitools.Issued
type Credential = brokeraitools.Credential
type DeviceSemanticEvidence struct {
	Description brokersemantic.Description `json:"description"`
	State       brokerstate.Evidence       `json:"state"`
}

const (
	Describe  = brokeraitools.Describe
	Telemetry = brokeraitools.Telemetry
	Preview   = brokeraitools.Preview
	Result    = brokeraitools.Result
)

var (
	ErrInvalid      = brokeraitools.ErrInvalid
	ErrUnauthorized = brokeraitools.ErrUnauthorized
	ErrBudget       = brokeraitools.ErrBudget
	ErrCapacity     = brokeraitools.ErrCapacity
)

func Delegations(client redis.UniversalClient) *brokeraitools.Store { return brokeraitools.New(client) }
func ValidateScope(devices, scopes []string) error {
	return brokeraitools.ValidateScope(devices, scopes)
}
func DescribeDevice(ctx context.Context, db *gorm.DB, desc brokersemantic.Description, s Subject, id string) (DeviceSemanticEvidence, error) {
	if desc.Pins.TenantID != s.TenantID || desc.Pins.SubjectID != s.UserID || desc.Pins.DeviceID != id {
		return DeviceSemanticEvidence{}, ErrUnauthorized
	}
	state, err := brokerstate.New(db).InspectCurrent(ctx, s.TenantID, id)
	return DeviceSemanticEvidence{Description: desc, State: state}, err
}
