package servicecredential

import (
	"context"
	"database/sql"
	"time"
)

// hapLightReading is the only result allowed out of the trusted protocol
// operation. No arbitrary fields, provider key, or transport error strings.
type hapLightReading struct {
	On         bool
	Brightness *uint8
}

// hapTrustedRead must be implemented by the independently trusted local
// transport, never by a public plugin-supplied callback. It must use the
// exact target AID, honor ctx and avoid retaining the supplied secret.
type hapTrustedRead func(context.Context, HAPTarget, []byte) (hapLightReading, error)

// readHAPForAuthorizedTarget keeps the bridge-wide key within the trusted
// policy/transport boundary. It is intentionally package-private and neither
// exposed to HTTP nor registered. A read result is discarded on expiry,
// credential replacement, owner/runtime revocation or policy change whilst
// the network operation is in flight. No network while holding DB locks.
func (g *GrantStore) readHAPForAuthorizedTarget(ctx context.Context, keys KeyProvider, raw string, id RuntimeIdentity, s Scope, target HAPTarget, transport hapTrustedRead) (hapLightReading, error) {
	var zero hapLightReading
	if g == nil || g.db == nil || ctx == nil || transport == nil {
		return zero, ErrDenied
	}
	hash, e := grantHash(raw)
	if e != nil {
		return zero, e
	}
	// Consuming this one-shot handle is the sole authority to use a key.
	body, e := g.useHAPForAuthorizedTarget(ctx, keys, raw, id, s, "read", target)
	if e != nil {
		return zero, e
	}
	defer clear(body)
	var expires time.Time
	if e = g.db.QueryRowContext(ctx, "SELECT expires_at FROM service_access_credential_grants WHERE grant_sha256=$1 AND used_at IS NOT NULL", hash).Scan(&expires); e != nil {
		return zero, ErrDenied
	}
	// Recheck immediately before wire work (revocation may have happened just
	// after key release), and use a bounded timeout. Never retry the handle.
	if e = g.recheckHAPRead(ctx, hash, id, s, target); e != nil {
		return zero, e
	}
	op, cancel := context.WithDeadline(ctx, expires)
	defer cancel()
	if op.Err() != nil {
		return zero, ErrDenied
	}
	result, e := transport(op, target, body)
	if e != nil || op.Err() != nil {
		return zero, ErrUnavailable
	}
	if result.Brightness != nil && *result.Brightness > 100 {
		return zero, ErrInvalid
	}
	if e = g.recheckHAPRead(op, hash, id, s, target); e != nil {
		return zero, e
	}
	// Copy optional scalar; transport retains no authority over the result.
	if result.Brightness != nil {
		b := *result.Brightness
		result.Brightness = &b
	}
	return result, nil
}

func (g *GrantStore) recheckHAPRead(ctx context.Context, hash string, id RuntimeIdentity, s Scope, target HAPTarget) error {
	tx, e := g.db.BeginTx(ctx, nil)
	if e != nil {
		return ErrUnavailable
	}
	defer tx.Rollback()
	var owner OwnerPrincipal
	owner.Authority = "TENANT_ADMIN"
	var issuedTarget, issuedCredential int64
	var used sql.NullTime
	e = tx.QueryRowContext(ctx, `SELECT g.issuer_user_id,g.tenant_id,g.issuer_auth_version,g.expires_at,g.used_at,
        h.target_revision,g.credential_revision FROM service_access_credential_grants g
        JOIN service_access_hap_grant_targets h ON h.grant_sha256=g.grant_sha256
        WHERE g.grant_sha256=$1 AND g.access_id=$2 AND g.tenant_id=$3 AND g.service_plugin_id=$4
        AND g.service_identifier=$5 AND g.kind=$6 AND g.instance_id=$7 AND g.plugin_instance=$8
        AND g.generation=$9 AND g.operation='read' AND g.expires_at>clock_timestamp()`,
		hash, s.AccessID, s.TenantID, s.ServicePluginID, s.ServiceIdentifier, s.Kind, id.InstanceID, id.PluginInstance, id.Generation).
		Scan(&owner.UserID, &owner.TenantID, &owner.AuthVersion, &owner.ExpiresAt, &used, &issuedTarget, &issuedCredential)
	if e != nil || !used.Valid || owner.TenantID != s.TenantID {
		return ErrDenied
	}
	if e = lockOwner(ctx, tx, owner); e != nil {
		return e
	}
	currentCredential, _, e := lockGrantScope(ctx, tx, id, s)
	if e != nil || currentCredential != issuedCredential {
		return ErrDenied
	}
	currentTarget, e := lockHAPTarget(ctx, tx, s, currentCredential, target)
	if e != nil || currentTarget != issuedTarget {
		return ErrDenied
	}
	if e = tx.Commit(); e != nil {
		return ErrUnavailable
	}
	return nil
}
