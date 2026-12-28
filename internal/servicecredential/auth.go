package servicecredential

import "time"

// RuntimeIdentity corresponds to verified internal/pluginidentity.Identity fields.
// Integration must derive it solely from managed identity middleware and verify liveness
// in same transaction as the one-shot grant; never bind JSON fields into this type.
type RuntimeIdentity struct {
	InstanceID, PluginInstance, ServiceIdentifier, TenantID string
	Generation                                              int64
}

// Grant is an authoritative server-side row returned by private grant repository, NOT request data.
// Integration must lock and consume it with runtime identity/access in same DB transaction.
// This pure matcher is only a predicate, not authentication or an issuance/consumption service.
type Grant struct {
	Scope                                 Scope
	InstanceID, PluginInstance, Operation string
	Generation                            int64
	ExpiresAt                             time.Time
	Used                                  bool
}

func MatchGrant(id RuntimeIdentity, g Grant, s Scope, operation string, now time.Time) bool {
	if operation != "discover" && operation != "read" {
		return false
	}
	return s.valid() && g.Scope == s && !g.Used && now.Before(g.ExpiresAt) &&
		id.InstanceID != "" && id.InstanceID == g.InstanceID && id.PluginInstance != "" && id.PluginInstance == g.PluginInstance &&
		id.Generation > 0 && id.Generation == g.Generation && id.ServiceIdentifier == s.ServiceIdentifier &&
		(id.TenantID == "" || id.TenantID == s.TenantID) && g.Operation == operation
}

// OwnerMayProvision is a predicate over verified tenant-admin claims and authoritative row.
// Deliberately no platform admin or delegated token fallback.
func OwnerMayProvision(tenant, authority string, delegated bool, s Scope) bool {
	return s.valid() && tenant == s.TenantID && authority == "TENANT_ADMIN" && !delegated
}
