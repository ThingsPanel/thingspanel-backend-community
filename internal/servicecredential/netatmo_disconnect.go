package servicecredential

import (
	"context"
	"database/sql"
	"errors"
)

// Disconnect is a local revocation of the exact authorized access. It is usable
// even when the plugin is stopped or its runtime identity expired. It never
// calls a vendor endpoint, removes devices/history, or mutates another access.
// Existing in-flight browser/refresh/poll outcomes cannot restore credentials.
func (g *GrantStore) disconnectNetatmo(ctx context.Context, keys KeyProvider, owner OwnerPrincipal, access string, policy *netatmoPolicy, sessionLive func(context.Context) bool) error {
	if g == nil || g.db == nil || keys == nil || sessionLive == nil {
		return ErrDenied
	}
	entry, app, e := policy.resolve(owner, access)
	if e != nil {
		return e
	}
	tx, e := g.db.BeginTx(ctx, nil)
	if e != nil {
		return ErrUnavailable
	}
	defer tx.Rollback()
	if e = lockOwner(ctx, tx, owner); e != nil {
		return e
	}
	s := Scope{TenantID: owner.TenantID, AccessID: access, ServiceIdentifier: "netatmo-weather", Kind: "netatmo_oauth_v1"}
	if e = tx.QueryRowContext(ctx, `SELECT p.id FROM service_access a JOIN service_plugins p ON p.id=a.service_plugin_id WHERE a.id=$1 AND a.tenant_id=$2 AND p.service_type=2 AND p.service_identifier='netatmo-weather' FOR UPDATE OF a,p`, access, owner.TenantID).Scan(&s.ServicePluginID); e != nil || !s.valid() {
		return ErrDenied
	}
	// Match the ordering of the connect and poll transaction: credential row
	// before the consent row. Scope comes from the actual current access.
	var revision int64
	var status string
	e = tx.QueryRowContext(ctx, `SELECT revision,state FROM service_access_credentials WHERE `+scopeWhere+` FOR UPDATE`, scopeArgs(s)...).Scan(&revision, &status)
	if e != nil && !errors.Is(e, sql.ErrNoRows) {
		return ErrUnavailable
	}
	var station, appHash string
	e = tx.QueryRowContext(ctx, `SELECT target_station,app_sha256 FROM service_access_netatmo_connect WHERE access_id=$1 AND tenant_id=$2 AND service_plugin_id=$3 FOR UPDATE`, s.AccessID, s.TenantID, s.ServicePluginID).Scan(&station, &appHash)
	if e != nil && !errors.Is(e, sql.ErrNoRows) {
		return ErrUnavailable
	}
	if e == nil && (station != entry.Station || appHash != app.fingerprint()) {
		return ErrDenied
	}
	if !sessionLive(ctx) {
		return ErrDenied
	}
	if revision > 0 && status != "revoked" {
		if revision == 9223372036854775807 {
			return ErrConflict
		}
		if e = NewStore(tx, keys).Revoke(ctx, s, revision); e != nil {
			return e
		}
	}
	// Cancel a pending/exchanging callback without reusing its state. Retain
	// the pinned target and metadata so subsequent Connect cannot switch it.
	if _, e = tx.ExecContext(ctx, `UPDATE service_access_netatmo_connect SET phase='finished',authorized_revision=NULL,expires_at=clock_timestamp() WHERE access_id=$1 AND tenant_id=$2 AND service_plugin_id=$3 AND phase<>'finished'`, s.AccessID, s.TenantID, s.ServicePluginID); e != nil {
		return ErrUnavailable
	}
	if !sessionLive(ctx) {
		return ErrDenied
	}
	if e = tx.Commit(); e != nil {
		return ErrUnavailable
	}
	return nil
}
