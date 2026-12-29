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
	if !s.valid() || id.InstanceID == "" || id.PluginInstance != s.ServiceIdentifier || id.Generation <= 0 || id.ServiceIdentifier != s.ServiceIdentifier || (id.TenantID != "" && id.TenantID != s.TenantID) {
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
 JOIN plugin_installations i ON i.plugin_id=r.plugin_instance AND i.tenant_id=r.tenant_id
 WHERE a.id=$1 AND a.tenant_id=$2 AND a.service_plugin_id=$3 AND p.service_identifier=$4
 AND c.tenant_id=$2 AND c.service_plugin_id=$3 AND c.service_identifier=$4 AND c.kind=$5
 AND p.service_type=2 AND r.plugin_instance=$7 AND r.tenant_id=$8 AND r.service_identifier=$4 AND r.generation=$9
 AND i.generation=r.generation AND i.state='enabled' AND i.desired='enabled' AND i.health='ok'
 FOR UPDATE OF a,p,c,r,i`, args(s, id.InstanceID, id.PluginInstance, id.TenantID, id.Generation)...).Scan(&rev, &state, &expires, &revoked)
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

// OwnerPrincipal is built exclusively from already authenticated, current server
// claims; no HTTP request field may populate this value. The database rechecks
// the exact user, tenant, role, auth version and expiry under row lock. It is
// still the caller's responsibility to authorize the requested device target,
// operation and callback transport. No API/SDK route is installed here.
type OwnerPrincipal struct {
	UserID, TenantID, Authority string
	AuthVersion                 int64
	Delegated                   bool
	ExpiresAt                   time.Time
}

// IssuedGrant is for the authenticated backend-to-plugin callback only. The raw
// handle is never returned by a public handler or persisted in logs/vouchers.
type IssuedGrant struct {
	raw      string
	Identity RuntimeIdentity
	Scope    Scope
}

// Avoid accidental logging or web serialization of the handle and identifiers.
func (IssuedGrant) String() string               { return "[private credential grant]" }
func (IssuedGrant) GoString() string             { return "[private credential grant]" }
func (IssuedGrant) MarshalJSON() ([]byte, error) { return nil, ErrDenied }

func lockOwner(ctx context.Context, tx *sql.Tx, owner OwnerPrincipal) error {
	if owner.UserID == "" || owner.TenantID == "" || owner.Authority != "TENANT_ADMIN" || owner.Delegated || owner.AuthVersion < 0 || owner.ExpiresAt.IsZero() {
		return ErrDenied
	}
	var id string
	var now time.Time
	e := tx.QueryRowContext(ctx, `SELECT id,clock_timestamp() FROM users WHERE id=$1 AND tenant_id=$2 AND authority='TENANT_ADMIN' AND status='N' AND auth_version=$3 FOR UPDATE`, owner.UserID, owner.TenantID, owner.AuthVersion).Scan(&id, &now)
	if e != nil || !owner.ExpiresAt.After(now) {
		return ErrDenied
	}
	return nil
}

// IssueForOwner accepts only the already authorized access ID and operation.
// Service, credential kind, tenant and exact enabled runtime are derived from
// authoritative rows; a caller cannot choose an unrelated or stale instance.
// The platform installer currently owns one shared instance per plugin, so
// tenant-specific installations are deliberately not inferred or substituted.
func (g *GrantStore) IssueForOwner(ctx context.Context, owner OwnerPrincipal, accessID, operation string, ttl time.Duration) (IssuedGrant, error) {
	return g.issueForOwner(ctx, owner, accessID, operation, ttl, nil)
}

func (g *GrantStore) issueForOwner(ctx context.Context, owner OwnerPrincipal, accessID, operation string, ttl time.Duration, target *HAPTarget) (IssuedGrant, error) {
	var out IssuedGrant
	if g == nil || g.db == nil || !grantOperation(operation) || accessID == "" || ttl <= 0 || ttl > 30*time.Second {
		return out, ErrDenied
	}
	tx, e := g.db.BeginTx(ctx, nil)
	if e != nil {
		return out, ErrUnavailable
	}
	defer tx.Rollback()
	if e = lockOwner(ctx, tx, owner); e != nil {
		return out, e
	}
	var s Scope
	var id RuntimeIdentity
	e = tx.QueryRowContext(ctx, `SELECT a.tenant_id,a.id,a.service_plugin_id,p.service_identifier,c.kind,
 r.instance_id,r.plugin_instance,r.service_identifier,r.tenant_id,r.generation
 FROM service_access a JOIN service_plugins p ON p.id=a.service_plugin_id
 JOIN service_access_credentials c ON c.access_id=a.id AND c.tenant_id=a.tenant_id AND c.service_plugin_id=p.id AND c.service_identifier=p.service_identifier
 JOIN plugin_installations i ON i.plugin_id=p.service_identifier AND i.tenant_id=''
 JOIN plugin_runtime_identities r ON r.plugin_instance=i.plugin_id AND r.tenant_id=i.tenant_id AND r.generation=i.generation AND r.service_identifier=p.service_identifier
 WHERE a.id=$1 AND a.tenant_id=$2 AND p.service_type=2 AND i.state='enabled' AND i.desired='enabled' AND i.health='ok'`, accessID, owner.TenantID).Scan(&s.TenantID, &s.AccessID, &s.ServicePluginID, &s.ServiceIdentifier, &s.Kind, &id.InstanceID, &id.PluginInstance, &id.ServiceIdentifier, &id.TenantID, &id.Generation)
	if e != nil || !s.valid() {
		return out, ErrDenied
	}
	rev, lease, e := lockGrantScope(ctx, tx, id, s)
	if e != nil {
		return out, e
	}
	var targetRevision int64
	if target != nil {
		targetRevision, e = lockHAPTarget(ctx, tx, s, rev, *target)
		if e != nil {
			return out, e
		}
	}
	var now time.Time
	if e = tx.QueryRowContext(ctx, "SELECT clock_timestamp()").Scan(&now); e != nil {
		return out, ErrUnavailable
	}
	expiry := now.Add(ttl)
	if lease.Before(expiry) {
		expiry = lease
	}
	if owner.ExpiresAt.Before(expiry) {
		expiry = owner.ExpiresAt
	}
	if !expiry.After(now) {
		return out, ErrDenied
	}
	var b [32]byte
	if _, e = rand.Read(b[:]); e != nil {
		return out, ErrUnavailable
	}
	raw := hex.EncodeToString(b[:])
	hash, _ := grantHash(raw)
	_, e = tx.ExecContext(ctx, `INSERT INTO service_access_credential_grants
 (access_id,tenant_id,service_plugin_id,service_identifier,kind,instance_id,plugin_instance,generation,credential_revision,operation,issued_at,expires_at,grant_sha256,issuer_user_id,issuer_auth_version)
 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)`, args(s, id.InstanceID, id.PluginInstance, id.Generation, rev, operation, now, expiry, hash, owner.UserID, owner.AuthVersion)...)
	if e != nil {
		return out, ErrUnavailable
	}
	if target != nil {
		if _, e = tx.ExecContext(ctx, "INSERT INTO service_access_hap_grant_targets(grant_sha256,target_revision) VALUES($1,$2)", hash, targetRevision); e != nil {
			return out, ErrUnavailable
		}
	}
	if e = tx.Commit(); e != nil {
		return out, ErrUnavailable
	}
	return IssuedGrant{raw: raw, Identity: id, Scope: s}, nil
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
	// Fetch only issuer metadata; recheck current account before locking access
	// (same order as issuance). A concurrent downgrade/revocation fences use.
	var owner OwnerPrincipal
	owner.Authority = "TENANT_ADMIN"
	e = tx.QueryRowContext(ctx, `SELECT issuer_user_id,tenant_id,issuer_auth_version,expires_at FROM service_access_credential_grants WHERE grant_sha256=$1 AND used_at IS NULL`, hash).Scan(&owner.UserID, &owner.TenantID, &owner.AuthVersion, &owner.ExpiresAt)
	if e != nil || owner.TenantID != s.TenantID {
		return ErrDenied
	}
	if e = lockOwner(ctx, tx, owner); e != nil {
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
