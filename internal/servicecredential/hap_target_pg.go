package servicecredential

import (
	"context"
	"database/sql"
	"net/netip"
	"time"
)

// HAPTarget is an authoritative, independently owner-approved bridge endpoint and
// child accessory. One access is scoped to one child AID. It is not request JSON.
type HAPTarget struct {
	IP          netip.Addr
	Port        uint16
	AccessoryID string
	AID         uint16
}

func (t HAPTarget) valid() bool {
	return t.IP.Is4() && t.IP.IsPrivate() && !t.IP.IsLoopback() &&
		t.Port >= 1024 && hapAccessoryID.MatchString(t.AccessoryID) && t.AID > 0
}

// lockHAPTarget requires the caller already hold the scope/credential row
// locks. Use the DB-stored approved child and the credential revision; policy
// changes or replacement of a credential fence previously issued grants.
func lockHAPTarget(ctx context.Context, tx *sql.Tx, s Scope, credentialRevision int64, t HAPTarget) (int64, error) {
	if s.Kind != "hap_ip_v1" || !t.valid() {
		return 0, ErrDenied
	}
	var revision int64
	e := tx.QueryRowContext(ctx, `SELECT revision FROM service_access_hap_targets
        WHERE access_id=$1 AND tenant_id=$2 AND service_plugin_id=$3
        AND credential_revision=$4 AND approved_ip=$5 AND approved_port=$6
        AND approved_accessory_id=$7 AND approved_aid=$8 AND active
        FOR UPDATE`, s.AccessID, s.TenantID, s.ServicePluginID, credentialRevision, t.IP.String(), int(t.Port), t.AccessoryID, int(t.AID)).Scan(&revision)
	if e != nil {
		return 0, ErrDenied
	}
	return revision, nil
}

// SetHAPTargetForOwner is review-only, not a route. The trusted owner adapter
// must authenticate and authorize the access and independently verify the AID
// against the owner's physical accessory. The DB checks the current owner,
// access, plugin, ready credential, exact pairing record, expected policy
// revision, and expected credential revision atomically. The raw key is never
// returned from this operation. A replacement must explicitly reapprove AID.
func (g *GrantStore) SetHAPTargetForOwner(ctx context.Context, keys KeyProvider, owner OwnerPrincipal, s Scope, expectedPolicy, expectedCredential int64, t HAPTarget) (int64, error) {
	if g == nil || g.db == nil || ctx == nil || keys == nil || s.Kind != "hap_ip_v1" || !s.valid() ||
		!t.valid() || owner.TenantID != s.TenantID || expectedPolicy < 0 || expectedCredential <= 0 {
		return 0, ErrDenied
	}
	tx, e := g.db.BeginTx(ctx, nil)
	if e != nil {
		return 0, ErrUnavailable
	}
	defer tx.Rollback()
	if e = lockOwner(ctx, tx, owner); e != nil {
		return 0, e
	}
	if e = lockHAPOwnerScope(ctx, tx, s, expectedCredential); e != nil {
		return 0, e
	}
	body, rev, e := NewStore(tx, keys).ReadReady(ctx, s)
	if e != nil {
		return 0, e
	}
	defer clear(body)
	if rev != expectedCredential || ValidateHAPRecord(body, t.IP, t.Port, t.AccessoryID) != nil {
		return 0, ErrDenied
	}
	var result sql.Result
	if expectedPolicy == 0 {
		result, e = tx.ExecContext(ctx, `INSERT INTO service_access_hap_targets
            (access_id,tenant_id,service_plugin_id,revision,credential_revision,approved_ip,approved_port,approved_accessory_id,approved_aid,active)
            VALUES($1,$2,$3,1,$4,$5,$6,$7,$8,true) ON CONFLICT(access_id) DO NOTHING`,
			s.AccessID, s.TenantID, s.ServicePluginID, expectedCredential, t.IP.String(), int(t.Port), t.AccessoryID, int(t.AID))
	} else {
		result, e = tx.ExecContext(ctx, `UPDATE service_access_hap_targets SET revision=revision+1,
          credential_revision=$4,approved_ip=$5,approved_port=$6,approved_accessory_id=$7,approved_aid=$8,active=true
          WHERE access_id=$1 AND tenant_id=$2 AND service_plugin_id=$3 AND revision=$9`,
			s.AccessID, s.TenantID, s.ServicePluginID, expectedCredential, t.IP.String(), int(t.Port), t.AccessoryID, int(t.AID), expectedPolicy)
	}
	if e = affected(result, e); e != nil {
		return 0, e
	}
	if e = tx.Commit(); e != nil {
		return 0, ErrUnavailable
	}
	return expectedPolicy + 1, nil
}

func lockHAPOwnerScope(ctx context.Context, tx *sql.Tx, s Scope, expectedCredential int64) error {
	var rev int64
	e := tx.QueryRowContext(ctx, `SELECT c.revision FROM service_access a
      JOIN service_plugins p ON p.id=a.service_plugin_id
      JOIN service_access_credentials c ON c.access_id=a.id
      WHERE a.id=$1 AND a.tenant_id=$2 AND a.service_plugin_id=$3
      AND p.service_identifier=$4 AND p.service_type=2
      AND c.tenant_id=$2 AND c.service_plugin_id=$3 AND c.service_identifier=$4 AND c.kind=$5 AND c.state='ready'
      FOR UPDATE OF a,p,c`, scopeArgs(s)...).Scan(&rev)
	if e != nil || rev != expectedCredential {
		return ErrDenied
	}
	return nil
}

// RevokeHAPTargetForOwner retains a tombstone/revision, invalidating pending
// grants without modifying the underlying bridge pairing or deleting history.
// It can revoke the policy even when a credential is already revoked/replaced.
func (g *GrantStore) RevokeHAPTargetForOwner(ctx context.Context, owner OwnerPrincipal, s Scope, expectedPolicy int64) error {
	if g == nil || g.db == nil || ctx == nil || s.Kind != "hap_ip_v1" || !s.valid() || owner.TenantID != s.TenantID || expectedPolicy <= 0 {
		return ErrDenied
	}
	tx, e := g.db.BeginTx(ctx, nil)
	if e != nil {
		return ErrUnavailable
	}
	defer tx.Rollback()
	if e = lockOwner(ctx, tx, owner); e != nil {
		return e
	}
	var access string
	e = tx.QueryRowContext(ctx, `SELECT a.id FROM service_access a JOIN service_plugins p ON p.id=a.service_plugin_id
        WHERE a.id=$1 AND a.tenant_id=$2 AND a.service_plugin_id=$3 AND p.service_identifier=$4 AND p.service_type=2
        FOR UPDATE OF a,p`, s.AccessID, s.TenantID, s.ServicePluginID, s.ServiceIdentifier).Scan(&access)
	if e != nil {
		return ErrDenied
	}
	r, e := tx.ExecContext(ctx, `UPDATE service_access_hap_targets SET active=false,revision=revision+1
      WHERE access_id=$1 AND tenant_id=$2 AND service_plugin_id=$3 AND revision=$4 AND active`, s.AccessID, s.TenantID, s.ServicePluginID, expectedPolicy)
	if e = affected(r, e); e != nil {
		return e
	}
	if e = tx.Commit(); e != nil {
		return ErrUnavailable
	}
	return nil
}

// IssueHAPForOwner issues a single-use private grant only for the currently
// approved target. The HAP key is still privileged; no production API or
// untrusted connector may receive it until trusted runtime controls exist.
func (g *GrantStore) IssueHAPForOwner(ctx context.Context, owner OwnerPrincipal, accessID string, t HAPTarget, ttl time.Duration) (IssuedGrant, error) {
	if !t.valid() {
		return IssuedGrant{}, ErrDenied
	}
	return g.issueForOwner(ctx, owner, accessID, "read", ttl, &t)
}
