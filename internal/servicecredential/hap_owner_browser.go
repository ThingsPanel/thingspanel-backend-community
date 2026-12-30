package servicecredential

import (
	"context"
	"database/sql"
)

// hapBrowserOwner is a review-only bridge from the real native session
// verifier to owner operations. The resolver is a trusted deployment-side
// policy, not user request fields. No HTTP endpoint, pairing key, PIN or
// arbitrary host is exposed by this component.
type hapOwnerResolve func(context.Context, OwnerPrincipal, string) (Scope, HAPTarget, error)
type hapBrowserOwner struct {
	verifier *BrowserSessionVerifier
	grants   *GrantStore
	resolve  hapOwnerResolve
}

func (b hapBrowserOwner) authorize(ctx context.Context, token, access string) (OwnerPrincipal, string, Scope, HAPTarget, error) {
	if b.verifier == nil || b.grants == nil || b.resolve == nil || access == "" {
		return OwnerPrincipal{}, "", Scope{}, HAPTarget{}, ErrDenied
	}
	owner, digest, e := b.verifier.live(ctx, token)
	if e != nil {
		return OwnerPrincipal{}, "", Scope{}, HAPTarget{}, e
	}
	scope, target, e := b.resolve(ctx, owner, access)
	if e != nil || !scope.valid() || scope.Kind != "hap_ip_v1" || scope.AccessID != access || scope.TenantID != owner.TenantID || !target.valid() {
		return OwnerPrincipal{}, "", Scope{}, HAPTarget{}, ErrDenied
	}
	return owner, digest, scope, target, nil
}
func (b hapBrowserOwner) enroll(ctx context.Context, keys KeyProvider, token, access string, transport hapTrustedEnroll) error {
	owner, digest, scope, target, e := b.authorize(ctx, token, access)
	if e != nil {
		return e
	}
	check := func(cx context.Context) error {
		current, session, s, t, e := b.authorize(cx, token, access)
		if e != nil || owner != current || digest != session || s != scope || t != target {
			return ErrDenied
		}
		return nil
	}
	return b.grants.enrollHAPForOwnerChecked(ctx, keys, owner, scope, target, transport, check)
}

// Only a bounded status enum, no raw target or secret returned.
// A claimed attempt after its deadline is ambiguous and must be resolved at
// the accessory; never offer an automatic retry or imply that it is unpaired.
func (b hapBrowserOwner) status(ctx context.Context, token, access string) (string, error) {
	owner, _, s, target, e := b.authorize(ctx, token, access)
	if e != nil {
		return "", e
	}
	tx, e := b.grants.db.BeginTx(ctx, nil)
	if e != nil {
		return "", ErrUnavailable
	}
	defer tx.Rollback()
	if e = lockOwner(ctx, tx, owner); e != nil {
		return "", e
	}
	var accessID string
	e = tx.QueryRowContext(ctx, `SELECT a.id FROM service_access a JOIN service_plugins p ON p.id=a.service_plugin_id
 WHERE a.id=$1 AND a.tenant_id=$2 AND a.service_plugin_id=$3 AND p.service_identifier=$4 AND p.service_type=2 FOR UPDATE OF a,p`, s.AccessID, s.TenantID, s.ServicePluginID, s.ServiceIdentifier).Scan(&accessID)
	if e != nil {
		return "", ErrDenied
	}
	var state string
	var inTime bool
	e = tx.QueryRowContext(ctx, `SELECT state,expires_at>clock_timestamp() FROM service_access_hap_enroll_attempts
 WHERE access_id=$1 AND tenant_id=$2 AND service_plugin_id=$3`, s.AccessID, s.TenantID, s.ServicePluginID).Scan(&state, &inTime)
	result := "not_paired"
	if e == sql.ErrNoRows {
		// A legacy credential/policy is not equivalent to no pairing.
		var exists bool
		if e = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM service_access_credentials WHERE access_id=$1) OR EXISTS(SELECT 1 FROM service_access_hap_targets WHERE access_id=$1)`, s.AccessID).Scan(&exists); e != nil {
			return "", ErrUnavailable
		}
		if exists {
			result = "owner_check_required"
		}
	} else if e != nil {
		return "", ErrUnavailable
	} else if state == "claimed" {
		result = "owner_check_required"
		if inTime {
			result = "pairing_pending"
		}
	} else if state == "completed" {
		var ready bool
		e = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM service_access_hap_targets t JOIN service_access_credentials c ON c.access_id=t.access_id
  WHERE t.access_id=$1 AND t.tenant_id=$2 AND t.service_plugin_id=$3 AND t.active AND c.state='ready' AND t.credential_revision=c.revision
  AND t.approved_ip=$4 AND t.approved_port=$5 AND t.approved_accessory_id=$6 AND t.approved_aid=$7
  AND c.tenant_id=$2 AND c.service_plugin_id=$3 AND c.service_identifier=$8 AND c.kind='hap_ip_v1')`, s.AccessID, s.TenantID, s.ServicePluginID, target.IP.String(), int(target.Port), target.AccessoryID, int(target.AID), s.ServiceIdentifier).Scan(&ready)
		if e != nil {
			return "", ErrUnavailable
		}
		result = "owner_check_required"
		if ready {
			result = "paired"
		}
	} else {
		return "", ErrDenied
	}
	if e = tx.Commit(); e != nil {
		return "", ErrUnavailable
	}
	return result, nil
}
