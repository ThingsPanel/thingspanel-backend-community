package servicecredential

import (
	"context"
	"database/sql"
	"time"
)

// New HAP enrollment is intentionally internal; the trusted owner adapter must
// verify current physical target, owner session/CSRF and independently supplied PIN.
// Pair Setup can mutate a real accessory before we get its result, so never retry
// an uncertain attempt or silently reset/unpair; owner intervention is required.
type hapTrustedEnroll func(context.Context, HAPTarget) ([]byte, error)

// enrollHAPForOwner reserves exactly one initial attempt for an unprovisioned
// access. No database locks during external SRP. Keep a durable terminal fence
// even on transport failure, recheck owner/current scope after the operation,
// and atomically persist the encrypted record and exact target policy.
func (g *GrantStore) enrollHAPForOwner(ctx context.Context, keys KeyProvider, owner OwnerPrincipal, s Scope, target HAPTarget, transport hapTrustedEnroll) error {
	return g.enrollHAPForOwnerChecked(ctx, keys, owner, s, target, transport, nil)
}
func (g *GrantStore) enrollHAPForOwnerChecked(ctx context.Context, keys KeyProvider, owner OwnerPrincipal, s Scope, target HAPTarget, transport hapTrustedEnroll, check func(context.Context) error) error {
	if g == nil || g.db == nil || ctx == nil || keys == nil || transport == nil || s.Kind != "hap_ip_v1" || !s.valid() || owner.TenantID != s.TenantID || !target.valid() {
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
	if e = lockHAPUnprovisioned(ctx, tx, s); e != nil {
		return e
	}
	var expiry time.Time
	if e = tx.QueryRowContext(ctx, "SELECT clock_timestamp()+interval '30 seconds'").Scan(&expiry); e != nil {
		return ErrUnavailable
	}
	if owner.ExpiresAt.Before(expiry) {
		expiry = owner.ExpiresAt
	}
	r, e := tx.ExecContext(ctx, `INSERT INTO service_access_hap_enroll_attempts (access_id,tenant_id,service_plugin_id,issuer_user_id,issuer_auth_version,
  approved_ip,approved_port,approved_accessory_id,approved_aid,expires_at,state)
  VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,'claimed') ON CONFLICT(access_id) DO NOTHING`,
		s.AccessID, s.TenantID, s.ServicePluginID, owner.UserID, owner.AuthVersion, target.IP.String(), int(target.Port), target.AccessoryID, int(target.AID), expiry)
	if e = affected(r, e); e != nil {
		return e
	}
	if e = tx.Commit(); e != nil {
		return ErrUnavailable
	}
	op, cancel := context.WithDeadline(ctx, expiry)
	defer cancel()
	if op.Err() != nil {
		return ErrDenied
	}
	if check != nil {
		if e = check(op); e != nil {
			return ErrDenied
		}
	}
	body, e := transport(op, target)
	if body != nil {
		defer clear(body)
	}
	if e != nil || op.Err() != nil || ValidateHAPRecord(body, target.IP, target.Port, target.AccessoryID) != nil {
		return ErrUnavailable
	}
	if check != nil {
		if e = check(op); e != nil {
			return ErrDenied
		}
	}
	// Complete atomically, and never re-open a claimed attempt if completion fails.
	tx, e = g.db.BeginTx(op, nil)
	if e != nil {
		return ErrUnavailable
	}
	defer tx.Rollback()
	if e = lockOwner(op, tx, owner); e != nil {
		return e
	}
	if e = lockHAPUnprovisioned(op, tx, s); e != nil {
		return e
	}
	r, e = tx.ExecContext(op, `UPDATE service_access_hap_enroll_attempts SET state='completed'
  WHERE access_id=$1 AND tenant_id=$2 AND service_plugin_id=$3 AND issuer_user_id=$4 AND issuer_auth_version=$5
  AND approved_ip=$6 AND approved_port=$7 AND approved_accessory_id=$8 AND approved_aid=$9
  AND state='claimed' AND expires_at>clock_timestamp()`, s.AccessID, s.TenantID, s.ServicePluginID, owner.UserID, owner.AuthVersion, target.IP.String(), int(target.Port), target.AccessoryID, int(target.AID))
	if e = affected(r, e); e != nil {
		return e
	}
	if e = NewStore(tx, keys).Provision(op, s, 0, body); e != nil {
		return e
	}
	r, e = tx.ExecContext(op, `INSERT INTO service_access_hap_targets
  (access_id,tenant_id,service_plugin_id,revision,credential_revision,approved_ip,approved_port,approved_accessory_id,approved_aid,active)
  VALUES($1,$2,$3,1,1,$4,$5,$6,$7,true)`, s.AccessID, s.TenantID, s.ServicePluginID, target.IP.String(), int(target.Port), target.AccessoryID, int(target.AID))
	if e = affected(r, e); e != nil {
		return e
	}
	if e = tx.Commit(); e != nil {
		return ErrUnavailable
	}
	return nil
}

func lockHAPUnprovisioned(ctx context.Context, tx *sql.Tx, s Scope) error {
	var access string
	e := tx.QueryRowContext(ctx, `SELECT a.id FROM service_access a JOIN service_plugins p ON p.id=a.service_plugin_id
 WHERE a.id=$1 AND a.tenant_id=$2 AND a.service_plugin_id=$3 AND p.service_identifier=$4 AND p.service_type=2
 FOR UPDATE OF a,p`, s.AccessID, s.TenantID, s.ServicePluginID, s.ServiceIdentifier).Scan(&access)
	if e != nil {
		return ErrDenied
	}
	var exists bool
	e = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM service_access_credentials WHERE access_id=$1)
 OR EXISTS(SELECT 1 FROM service_access_hap_targets WHERE access_id=$1)`, s.AccessID).Scan(&exists)
	if e != nil || exists {
		return ErrDenied
	}
	return nil
}
