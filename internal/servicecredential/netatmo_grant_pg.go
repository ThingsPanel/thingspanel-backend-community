package servicecredential

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"
)

// errNewGrantRequired is returned only when the rotating pair is durably
// committed. The caller MUST obtain a fresh owner-issued grant for that new
// credential revision; never reinterpret the consumed grant.
var errNewGrantRequired = errors.New("credential refreshed; new authorized grant required")

// useNetatmo is deliberately internal: only the already authenticated broker
// may call it. It returns only a fresh read_station access token, never the
// refresh token, and no network operation occurs without a committed grant
// and CAS refresh claim. App credentials come solely from operator key store.
// Full platform callback, tenant operation authorization and safe TLS transport
// are still required. Do not expose as an endpoint.
func (g *GrantStore) useNetatmo(ctx context.Context, keys KeyProvider, raw string, id RuntimeIdentity, s Scope, operation, clientID, clientSecret string) (string, error) {
	return g.useNetatmoWith(ctx, keys, raw, id, s, operation, clientID, clientSecret, netatmoClient(), netatmoTokenEndpoint, time.Now)
}

func (g *GrantStore) useNetatmoWith(ctx context.Context, keys KeyProvider, raw string, id RuntimeIdentity, s Scope, operation, clientID, clientSecret string, h *http.Client, endpoint string, now func() time.Time) (string, error) {
	if g.db == nil || s.Kind != "netatmo_oauth_v1" || s.ServiceIdentifier != "netatmo-weather" || !goodToken(clientID) || !goodToken(clientSecret) {
		return "", ErrDenied
	}
	tx, e := g.db.BeginTx(ctx, nil)
	if e != nil {
		return "", ErrUnavailable
	}
	defer tx.Rollback()
	if e = consumeInTx(ctx, tx, raw, id, s, operation); e != nil {
		return "", e
	}
	store := NewStore(tx, keys)
	body, rev, e := store.ReadReady(ctx, s)
	if e != nil {
		return "", e
	}
	defer clear(body)
	var pair netatmoPair
	if json.Unmarshal(body, &pair) != nil || !validNetatmoPair(pair) {
		return "", ErrInvalid
	}
	// Use the database clock for the grant and token timing; caller's clock
	// is used only by the fixed provider exchange fixture/adapter.
	var at time.Time
	if e = tx.QueryRowContext(ctx, "SELECT clock_timestamp()").Scan(&at); e != nil {
		return "", ErrUnavailable
	}
	if pair.ExpiresAt.After(at.Add(60 * time.Second)) {
		if e = tx.Commit(); e != nil {
			return "", ErrUnavailable
		}
		if !pair.ExpiresAt.After(now().Add(30 * time.Second)) {
			return "", ErrUnavailable
		}
		return pair.Access, nil
	}
	op, e := store.ClaimOAuth(ctx, s, rev)
	if e != nil {
		return "", e
	}
	if e = tx.Commit(); e != nil {
		return "", ErrUnavailable
	}
	if e = finishNetatmoClaim(ctx, g.db, keys, s, clientID, clientSecret, h, endpoint, now, pair, rev, op); e != nil {
		return "", e
	}
	return "", errNewGrantRequired
}
