package servicecredential

import "context"

// UseHAPForAuthorizedTarget is the constrained internal broker entry point for
// an independently authenticated and authorized owner callback. The approved
// target must come from trusted, current server-side device policy, never
// fields supplied by the plugin. Both current target policy and the target revision
// pinned at issuance are required. It returns one validated pairing record from
// a consumed single-use grant after the transaction commits. It does not
// replace live owner policy enforcement, route registration or SDK security.
func (g *GrantStore) UseHAPForAuthorizedTarget(ctx context.Context, keys KeyProvider, raw string, id RuntimeIdentity, s Scope, operation string, target HAPTarget) ([]byte, error) {
	if g == nil || g.db == nil || ctx == nil || keys == nil || s.Kind != "hap_ip_v1" || operation != "read" || !target.valid() {
		return nil, ErrDenied
	}
	tx, e := g.db.BeginTx(ctx, nil)
	if e != nil {
		return nil, ErrUnavailable
	}
	defer tx.Rollback()
	if e = consumeInTx(ctx, tx, raw, id, s, operation); e != nil {
		return nil, e
	}
	hash, e := grantHash(raw)
	if e != nil {
		return nil, e
	}
	var issuedRevision, credentialRevision int64
	if e = tx.QueryRowContext(ctx, `SELECT h.target_revision,g.credential_revision FROM service_access_hap_grant_targets h
       JOIN service_access_credential_grants g ON g.grant_sha256=h.grant_sha256
       WHERE h.grant_sha256=$1`, hash).Scan(&issuedRevision, &credentialRevision); e != nil {
		return nil, ErrDenied
	}
	targetRevision, e := lockHAPTarget(ctx, tx, s, credentialRevision, target)
	if e != nil || issuedRevision != targetRevision {
		return nil, ErrDenied
	}
	body, rev, e := NewStore(tx, keys).ReadReady(ctx, s)
	if e != nil {
		return nil, e
	}
	if rev != credentialRevision {
		clear(body)
		return nil, ErrDenied
	}
	if e = ValidateHAPRecord(body, target.IP, target.Port, target.AccessoryID); e != nil {
		clear(body)
		return nil, e
	}
	if e = tx.Commit(); e != nil {
		clear(body)
		return nil, ErrUnavailable
	}
	return body, nil
}
