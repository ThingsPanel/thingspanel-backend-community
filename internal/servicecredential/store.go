package servicecredential

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"
)

// Store is internal persistence component, never exported through routes as-is.
// Operations assume enclosing integration authorizes against live access/grant/runtime.
// Production adapter must coordinate authorization and row mutation in DB transaction.
// sql executor supports *sql.Tx or *sql.DB; caller owns transaction boundaries.
type Executor interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}
type Store struct {
	db  Executor
	box cipherBox
}

func NewStore(db Executor, keys KeyProvider) *Store { return &Store{db: db, box: cipherBox{keys}} }

const scopeWhere = "access_id=$1 AND tenant_id=$2 AND service_plugin_id=$3 AND service_identifier=$4 AND kind=$5"

func scopeArgs(s Scope) []any {
	return []any{s.AccessID, s.TenantID, s.ServicePluginID, s.ServiceIdentifier, s.Kind}
}
func args(s Scope, rest ...any) []any { return append(scopeArgs(s), rest...) }
func affected(r sql.Result, err error) error {
	if err != nil {
		return ErrUnavailable
	}
	n, e := r.RowsAffected()
	if e != nil {
		return ErrUnavailable
	}
	if n != 1 {
		return ErrConflict
	}
	return nil
}
func validOAuth(body []byte) bool {
	var obj struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
	}
	return json.Unmarshal(body, &obj) == nil && obj.AccessToken != "" && obj.RefreshToken != ""
}
func validBody(s Scope, body []byte) bool {
	return s.valid() && (s.Kind != "netatmo_oauth_v1" || validOAuth(body))
}

// Provision creates or owner-replaces at expected revision. Existing rows never deleted to avoid stale resurrection.
func (s *Store) Provision(ctx context.Context, p Scope, expected int64, body []byte) error {
	if !validBody(p, body) || expected < 0 {
		return ErrInvalid
	}
	version, blob, err := s.box.seal(p, expected+1, body)
	if err != nil {
		return err
	}
	if expected == 0 {
		return affected(s.db.ExecContext(ctx, "INSERT INTO service_access_credentials(access_id,tenant_id,service_plugin_id,service_identifier,kind,revision,key_version,ciphertext,state,updated_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,'ready',$9) ON CONFLICT(access_id) DO NOTHING", args(p, int64(1), version, blob, time.Now().UTC())...))
	}
	return affected(s.db.ExecContext(ctx, "UPDATE service_access_credentials SET revision=$6,key_version=$7,ciphertext=$8,state='ready',operation_id=NULL,claimed_at=NULL,updated_at=$9 WHERE "+scopeWhere+" AND revision=$10", args(p, expected+1, version, blob, time.Now().UTC(), expected)...))
}

// ReadReady is private vault consumer only. A plugin must not directly receive OAuth refresh token.
func (s *Store) ReadReady(ctx context.Context, p Scope) ([]byte, int64, error) {
	if !p.valid() {
		return nil, 0, ErrDenied
	}
	var rev int64
	var version int
	var cipher []byte
	err := s.db.QueryRowContext(ctx, "SELECT revision,key_version,ciphertext FROM service_access_credentials WHERE "+scopeWhere+" AND state='ready'", scopeArgs(p)...).Scan(&rev, &version, &cipher)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, 0, ErrConflict
		}
		return nil, 0, ErrUnavailable
	}
	body, err := s.box.open(p, rev, version, cipher)
	return body, rev, err
}

// ClaimOAuth reserves exactly one external refresh attempt. Caller commits transaction BEFORE
// provider call; never retries claim after ambiguous provider result. The caller must have
// read the current pair, checked expiry and authorized its revision before claim.
func (s *Store) ClaimOAuth(ctx context.Context, p Scope, expected int64) (string, error) {
	if !p.valid() || p.Kind != "netatmo_oauth_v1" || expected <= 0 {
		return "", ErrDenied
	}
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", ErrUnavailable
	}
	op := hex.EncodeToString(b)
	now := time.Now().UTC()
	err := affected(s.db.ExecContext(ctx, "UPDATE service_access_credentials SET state='refreshing',operation_id=$6,claimed_at=$7,updated_at=$7 WHERE "+scopeWhere+" AND revision=$8 AND state='ready'", args(p, op, now, expected)...))
	if err != nil {
		return "", err
	}
	return op, nil
}
func (s *Store) CompleteOAuth(ctx context.Context, p Scope, expected int64, op string, body []byte) error {
	if !p.valid() || p.Kind != "netatmo_oauth_v1" || op == "" || expected <= 0 || !validOAuth(body) {
		return ErrInvalid
	}
	version, blob, err := s.box.seal(p, expected+1, body)
	if err != nil {
		return err
	}
	return affected(s.db.ExecContext(ctx, "UPDATE service_access_credentials SET revision=$6,key_version=$7,ciphertext=$8,state='ready',operation_id=NULL,claimed_at=NULL,updated_at=$9 WHERE "+scopeWhere+" AND revision=$10 AND state='refreshing' AND operation_id=$11", args(p, expected+1, version, blob, time.Now().UTC(), expected, op)...))
}

// MarkUncertain fences old operation; no automatic retry after timeout/lost response.
func (s *Store) MarkUncertain(ctx context.Context, p Scope, expected int64, op string) error {
	if !p.valid() || p.Kind != "netatmo_oauth_v1" || op == "" || expected <= 0 {
		return ErrInvalid
	}
	return affected(s.db.ExecContext(ctx, "UPDATE service_access_credentials SET revision=$6,ciphertext=NULL,state='reauthorize',operation_id=NULL,claimed_at=NULL,updated_at=$7 WHERE "+scopeWhere+" AND revision=$8 AND state='refreshing' AND operation_id=$9", args(p, expected+1, time.Now().UTC(), expected, op)...))
}

// Revoke fences all in-flight operations; retain metadata revision.
func (s *Store) Revoke(ctx context.Context, p Scope, expected int64) error {
	if !p.valid() || expected <= 0 {
		return ErrInvalid
	}
	return affected(s.db.ExecContext(ctx, "UPDATE service_access_credentials SET revision=$6,ciphertext=NULL,state='revoked',operation_id=NULL,claimed_at=NULL,updated_at=$7 WHERE "+scopeWhere+" AND revision=$8", args(p, expected+1, time.Now().UTC(), expected)...))
}
