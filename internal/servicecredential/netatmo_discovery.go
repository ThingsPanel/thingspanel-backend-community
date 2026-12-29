package servicecredential

import (
	"context"
	"encoding/json"
)

// Discovery is the explicit tenant owner's one approved station after browser
// consent. It never asks the generic plugin voucher endpoint to enumerate
// another tenant's account. Only the existing platform external device number,
// generic non-private name, and whether it is already bound are returned.
// The successful Connect verified vendor access; discovery does not fabricate
// telemetry or claim online status. The real binding workflow must revalidate
// owner and exact discovery number before creating any device.
type netatmoDiscDevice struct {
	Name           string `json:"device_name"`
	Number         string `json:"device_number"`
	IsBind         bool   `json:"is_bind"`
	ProtocolConfig string `json:"protocol_config"`
}

func (g *GrantStore) netatmoDiscovery(ctx context.Context, owner OwnerPrincipal, access string, policy *netatmoPolicy) ([]netatmoDiscDevice, error) {
	if g == nil || g.db == nil || policy == nil {
		return nil, ErrDenied
	}
	entry, app, e := policy.resolve(owner, access)
	if e != nil {
		return nil, e
	}
	tx, e := g.db.BeginTx(ctx, nil)
	if e != nil {
		return nil, ErrUnavailable
	}
	defer tx.Rollback()
	n, e := lockNetatmoConnect(ctx, tx, owner, access)
	if e != nil || n.status != "ready" {
		return nil, ErrDenied
	}
	var station, hash, issuer string
	var version, rev int64
	e = tx.QueryRowContext(ctx, `SELECT target_station,app_sha256,issuer_user_id,issuer_auth_version,authorized_revision FROM service_access_netatmo_connect
 WHERE access_id=$1 AND tenant_id=$2 AND service_plugin_id=$3 AND phase='authorized' FOR UPDATE`, n.s.AccessID, n.s.TenantID, n.s.ServicePluginID).Scan(&station, &hash, &issuer, &version, &rev)
	if e != nil || station != entry.Station || hash != app.fingerprint() || issuer != owner.UserID || version != owner.AuthVersion || rev <= 0 || rev > n.revision {
		return nil, ErrDenied
	}
	ext := netatmoExternalNumber(station)
	var bound bool
	e = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM devices WHERE tenant_id=$1 AND service_access_id=$2 AND access_way='B' AND protocol_config->>'device_number'=$3)`, owner.TenantID, access, ext).Scan(&bound)
	if e != nil {
		return nil, ErrUnavailable
	}
	protocol, _ := json.Marshal(map[string]string{"device_number": ext})
	if e = tx.Commit(); e != nil {
		return nil, ErrUnavailable
	}
	return []netatmoDiscDevice{{"Netatmo Weather Station", ext, bound, string(protocol)}}, nil
}

// Fenced scheduler prerequisite: an initial device import request must match
// the exact current authorized number and may never carry provider credentials.
func (g *GrantStore) checkNetatmoBindingIntent(ctx context.Context, owner OwnerPrincipal, access, external string, policy *netatmoPolicy) error {
	list, e := g.netatmoDiscovery(ctx, owner, access, policy)
	if e != nil || len(list) != 1 || list[0].Number != external {
		return ErrDenied
	}
	return nil
}
