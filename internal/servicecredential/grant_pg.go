package servicecredential

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"time"
)

// GrantStore is an internal PostgreSQL-only review component. Do not register
// these methods as HTTP routes. Identity and owner fields MUST come from
// authenticated server principals, never the request. The caller must still
// enforce the user's operation, enabled/bound access, device/target policy,
// and authenticate the backend-to-plugin callback. No legacy identity fallback.
type GrantStore struct{ db *sql.DB }

func NewGrantStore(db *sql.DB) *GrantStore { return &GrantStore{db} }

func grantOperation(op string) bool { return op == "discover" || op == "read" }
func grantHash(raw string) (string, error) {
	b, e := hex.DecodeString(raw)
	if e != nil || len(b) != 32 {
		return "", ErrDenied
	}
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:]), nil
}

// Lock live scope, registration, managed identity and credential row together.
// A concurrently issued higher generation must lock/revoke the same identity
// row; check it after acquiring locks too. Existing access schema has no
// universal enabled column, so a production caller still needs runtime binding
// authorization. Credential revision is pinned to prevent stale grants after
// revoke/reprovision or token rotation.
func lockGrantScope(ctx context.Context, tx *sql.Tx, id RuntimeIdentity, s Scope) (int64, time.Time, error) {
	if !s.valid() || id.InstanceID == "" || id.PluginInstance == "" || id.Generation <= 0 || id.ServiceIdentifier != s.ServiceIdentifier || (id.TenantID != "" && id.TenantID != s.TenantID) {
		return 0, time.Time{}, ErrDenied
	}
	var rev int64
	var expires time.Time
	var revoked sql.NullTime
	var state string
	e := tx.QueryRowContext(ctx, `SELECT c.revision,c.state,r.expires_at,r.revoked_at
 FROM service_access a JOIN service_plugins p ON p.id=a.service_plugin_id
 JOIN service_access_credentials c ON c.access_id=a.id
 JOIN plugin_runtime_identities r ON r.instance_id=$6
 WHERE a.id=$1 AND a.tenant_id=$2 AND a.service_plugin_id=$3 AND p.service_identifier=$4
 AND c.tenant_id=$2 AND c.service_plugin_id=$3 AND c.service_identifier=$4 AND c.kind=$5
 AND r.plugin_instance=$7 AND r.tenant_id=$8 AND r.service_identifier=$4 AND r.generation=$9
 FOR UPDATE OF a,p,c,r`, args(s, id.InstanceID, id.PluginInstance, id.TenantID, id.Generation)...).Scan(&rev, &state, &expires, &revoked)
	if e != nil || revoked.Valid || state != "ready" {
		return 0, time.Time{}, ErrDenied
	}
	var now time.Time
	var newer bool
	e = tx.QueryRowContext(ctx, `SELECT clock_timestamp(), EXISTS(SELECT 1 FROM plugin_runtime_identities WHERE tenant_id=$1 AND plugin_instance=$2 AND generation>$3)`, id.TenantID, id.PluginInstance, id.Generation).Scan(&now, &newer)
	if e != nil || newer || !now.Before(expires) {
		return 0, time.Time{}, ErrDenied
	}
	return rev, expires, nil
}

// IssueForOwner creates a single-use short-lived grant only after an
// independently authenticated nondelegated tenant administrator's request.
// No runtime-generated polling grants or ability to mint from a bare access ID.
// The caller owns callback delivery and must never expose the raw grant to UI.
func (g *GrantStore) IssueForOwner(ctx context.Context, tenant, authority string, delegated bool, id RuntimeIdentity, s Scope, operation string, ttl time.Duration) (string, error) {
	if !OwnerMayProvision(tenant, authority, delegated, s) || !grantOperation(operation) || ttl <= 0 || ttl > 30*time.Second || g.db == nil {
		return "", ErrDenied
	}
	tx, e := g.db.BeginTx(ctx, nil)
	if e != nil {
		return "", ErrUnavailable
	}
	defer tx.Rollback()
	rev, lease, e := lockGrantScope(ctx, tx, id, s)
	if e != nil {
		return "", e
	}
	var now time.Time
	if e = tx.QueryRowContext(ctx, "SELECT clock_timestamp()").Scan(&now); e != nil {
		return "", ErrUnavailable
	}
	expiry := now.Add(ttl)
	if lease.Before(expiry) {
		expiry = lease
	}
	if !expiry.After(now) {
		return "", ErrDenied
	}
	var b [32]byte
	if _, e = rand.Read(b[:]); e != nil {
		return "", ErrUnavailable
	}
	raw := hex.EncodeToString(b[:])
	hash, _ := grantHash(raw)
	_, e = tx.ExecContext(ctx, `INSERT INTO service_access_credential_grants
 (access_id,tenant_id,service_plugin_id,service_identifier,kind,instance_id,plugin_instance,generation,credential_revision,operation,issued_at,expires_at,grant_sha256)
 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)`, args(s, id.InstanceID, id.PluginInstance, id.Generation, rev, operation, now, expiry, hash)...)
	if e != nil {
		return "", ErrUnavailable
	}
	if e = tx.Commit(); e != nil {
		return "", ErrUnavailable
	}
	return raw, nil
}

// consumeInTx must be followed by the intended private database operation in
// this SAME transaction; no external provider call or returned secret until the
// transaction commits. A rollback does not confirm consumption; no side effect
// may occur before commit. Runtime liveness/access/credential are locked first.
// The grant's DB row, not request fields, establishes authority.
func consumeInTx(ctx context.Context, tx *sql.Tx, raw string, id RuntimeIdentity, s Scope, operation string) error {
	if !grantOperation(operation) {
		return ErrDenied
	}
	hash, e := grantHash(raw)
	if e != nil {
		return e
	}
	rev, _, e := lockGrantScope(ctx, tx, id, s)
	if e != nil {
		return e
	}
	r, e := tx.ExecContext(ctx, `UPDATE service_access_credential_grants SET used_at=clock_timestamp()
 WHERE access_id=$1 AND tenant_id=$2 AND service_plugin_id=$3 AND service_identifier=$4 AND kind=$5
 AND instance_id=$6 AND plugin_instance=$7 AND generation=$8 AND credential_revision=$9 AND operation=$10
 AND grant_sha256=$11 AND used_at IS NULL AND expires_at>clock_timestamp()
 AND EXISTS (SELECT 1 FROM plugin_runtime_identities WHERE instance_id=$6 AND expires_at>clock_timestamp() AND revoked_at IS NULL)`, args(s, id.InstanceID, id.PluginInstance, id.Generation, rev, operation, hash)...)
	if e != nil {
		return ErrUnavailable
	}
	n, e := r.RowsAffected()
	if e != nil {
		return ErrUnavailable
	}
	if n != 1 {
		return ErrDenied
	}
	return nil
}

// UseHAP authorizes exactly one in-memory HAP record read. No Netatmo refresh
// token can pass this method. Never retry after an indeterminate commit, and
// never expose keys to untrusted clients. Revocation controls future grants,
// not secrets already delivered to a trusted runtime.
func (g *GrantStore) UseHAP(ctx context.Context, keys KeyProvider, raw string, id RuntimeIdentity, s Scope, operation string) ([]byte, error) {
	if s.Kind != "hap_ip_v1" || g.db == nil {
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
	if e = tx.Commit(); e != nil {
		clear(body)
		return nil, ErrUnavailable
	}
	return body, nil
}
