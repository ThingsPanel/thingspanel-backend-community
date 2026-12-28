package brokercontract

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"time"
)

// PluginContext is the immutable authorization snapshot associated with one
// plugin-socket grant. It is intentionally keyed by a scope-derived ID rather
// than by a reusable wire ClientID or connection ID.
type PluginContext struct {
	ID             string
	Principal      Principal
	BrokerCell     string
	BrokerInstance string
	ConnectionID   string
	Targets        []PluginTarget
	IssuedAt       time.Time
	ExpiresAt      time.Time
}

// MatchesIngress uses the time of receipt at the broker, even on redelivery.
func (c PluginContext) MatchesIngress(env Envelope) bool {
	const skew = 5 * time.Second
	m := env.Metadata
	return c.ID != "" && c.ID == m.PluginContextID && c.Principal.TenantID == m.TenantID &&
		c.Principal.DeviceID == env.DeviceID && c.Principal.Kind == m.PrincipalKind &&
		c.BrokerCell == m.BrokerCell && c.BrokerInstance == m.BrokerInstance &&
		c.ConnectionID != "" && c.ConnectionID == m.ConnectionID && len(c.Targets) > 0 &&
		!m.ObservedAt.Before(c.IssuedAt.Add(-skew)) && !m.ObservedAt.After(c.ExpiresAt.Add(skew))
}

// ExcludesTarget is definitive only for an explicit hint absent from the
// entire grant. A missing hint or an ambiguous match is not such a denial.
func (c PluginContext) ExcludesTarget(hint string) bool {
	if hint == "" || len(c.Targets) == 0 {
		return false
	}
	for _, target := range c.Targets {
		if target.DeviceID == hint || target.DeviceNumber == hint {
			return false
		}
	}
	return true
}

func PluginContextID(principal Principal, cell, instance, connectionID string, targets []PluginTarget) (string, error) {
	targets = append([]PluginTarget(nil), targets...)
	sort.Slice(targets, func(i, j int) bool {
		if targets[i].TenantID != targets[j].TenantID {
			return targets[i].TenantID < targets[j].TenantID
		}
		return targets[i].DeviceID < targets[j].DeviceID
	})
	data, err := json.Marshal(struct {
		Principal  Principal      `json:"principal"`
		Cell       string         `json:"cell"`
		Instance   string         `json:"instance"`
		Connection string         `json:"connection"`
		Targets    []PluginTarget `json:"targets"`
	}{principal, cell, instance, connectionID, targets})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}
