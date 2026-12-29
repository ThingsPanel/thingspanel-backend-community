package servicecredential

import (
	"context"
	"database/sql"
	"time"
)

// SweepAbandonedOAuth fences a bounded set of committed refresh claims older
// than the minimum safe interval. It never contacts a provider or reacquires
// a claim. A possibly applied refresh requires new owner authorization. Run
// only from a trusted internal operator worker on the private credential DB.
// A late provider response cannot restore the fenced revision.
func SweepAbandonedOAuth(ctx context.Context, db *sql.DB, age time.Duration, limit int) (int64, error) {
	if ctx == nil || db == nil || age < time.Minute || age > 24*time.Hour || limit < 1 || limit > 256 {
		return 0, ErrDenied
	}
	tx, e := db.BeginTx(ctx, nil)
	if e != nil {
		return 0, ErrUnavailable
	}
	defer tx.Rollback()
	res, e := tx.ExecContext(ctx, `WITH expired AS (SELECT access_id,revision FROM service_access_credentials WHERE kind='netatmo_oauth_v1' AND state='refreshing' AND claimed_at < clock_timestamp() - ($1 * interval '1 second') AND revision < 9223372036854775807 ORDER BY claimed_at,access_id LIMIT $2 FOR UPDATE SKIP LOCKED)
 UPDATE service_access_credentials c SET revision=c.revision+1,ciphertext=NULL,state='reauthorize',operation_id=NULL,claimed_at=NULL,updated_at=clock_timestamp() FROM expired e WHERE c.access_id=e.access_id AND c.revision=e.revision AND c.state='refreshing'`, int64(age/time.Second), limit)
	if e != nil {
		return 0, ErrUnavailable
	}
	n, e := res.RowsAffected()
	if e != nil || tx.Commit() != nil {
		return 0, ErrUnavailable
	}
	return n, nil
}

// RewrapReadyCredential moves one exact live ready credential to the new
// current key, incrementing revision. Existing grants on old revision become
// invalid. No plaintext leaves the transaction. No external API, no partially
// applied update, no rewrap of refreshing or revoked records. Scope must
// already be authorized by trusted internal maintenance; never expose a route.
func RewrapReadyCredential(ctx context.Context, db *sql.DB, keys KeyProvider, s Scope, expected int64) (int64, error) {
	if ctx == nil || db == nil || keys == nil || !s.valid() || expected <= 0 || expected == 9223372036854775807 {
		return 0, ErrDenied
	}
	tx, e := db.BeginTx(ctx, nil)
	if e != nil {
		return 0, ErrUnavailable
	}
	defer tx.Rollback()
	var rev int64
	var version int
	var blob []byte
	e = tx.QueryRowContext(ctx, "SELECT revision,key_version,ciphertext FROM service_access_credentials WHERE "+scopeWhere+" AND state='ready' FOR UPDATE", scopeArgs(s)...).Scan(&rev, &version, &blob)
	if e == sql.ErrNoRows || e == nil && rev != expected {
		return 0, ErrConflict
	}
	if e != nil {
		return 0, ErrUnavailable
	}
	active, _, e := keys.Current()
	if e != nil || active < version {
		return 0, ErrUnavailable
	}
	if active == version {
		// A mismatched or corrupt current-key ciphertext must not be declared verified.
		plain, verifyErr := (cipherBox{keys}).open(s, rev, version, blob)
		if verifyErr != nil {
			return 0, verifyErr
		}
		clear(plain)
		if tx.Commit() != nil {
			return 0, ErrUnavailable
		}
		return rev, nil
	}
	box := cipherBox{keys}
	body, e := box.open(s, rev, version, blob)
	if e != nil {
		return 0, e
	}
	defer func() {
		for i := range body {
			body[i] = 0
		}
	}()
	next, cipher, e := box.seal(s, rev+1, body)
	if e != nil || next != active {
		return 0, ErrUnavailable
	}
	if e = affected(tx.ExecContext(ctx, "UPDATE service_access_credentials SET revision=$6,key_version=$7,ciphertext=$8,updated_at=clock_timestamp() WHERE "+scopeWhere+" AND revision=$9 AND state='ready' AND key_version=$10", args(s, rev+1, next, cipher, rev, version)...)); e != nil {
		return 0, e
	}
	if tx.Commit() != nil {
		return 0, ErrUnavailable
	}
	return rev + 1, nil
}
