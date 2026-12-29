package servicecredential

import (
	"context"
	"net/netip"
)

// UseHAPForAuthorizedTarget is the constrained internal broker entry point for
// an independently authenticated and authorized owner callback. The approved
// target must come from trusted, current server-side device policy, never
// fields supplied by the plugin. It returns one validated pairing record from
// a consumed single-use grant after the transaction commits. It does not
// replace live owner policy enforcement, route registration or SDK security.
func (g *GrantStore) UseHAPForAuthorizedTarget(ctx context.Context, keys KeyProvider, raw string, id RuntimeIdentity, s Scope, operation string, ip netip.Addr, port uint16, accessoryID string) ([]byte, error) {
	if g == nil || g.db == nil || ctx == nil || keys == nil || s.Kind != "hap_ip_v1" {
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
	body, _, e := NewStore(tx, keys).ReadReady(ctx, s)
	if e != nil {
		return nil, e
	}
	if e = ValidateHAPRecord(body, ip, port, accessoryID); e != nil {
		clear(body)
		return nil, e
	}
	if e = tx.Commit(); e != nil {
		clear(body)
		return nil, ErrUnavailable
	}
	return body, nil
}
