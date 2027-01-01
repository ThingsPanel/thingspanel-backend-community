package servicecredential

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const netatmoTokenEndpoint = "https://api.netatmo.com/oauth2/token"

var errGrantReauthorization = errors.New("Netatmo refresh outcome unavailable: reauthorization required")

type netatmoPair struct {
	Access    string    `json:"access_token"`
	Refresh   string    `json:"refresh_token"`
	ExpiresAt time.Time `json:"expires_at"`
	Scope     []string  `json:"scope"`
}
type netatmoWireResponse struct {
	Access  string   `json:"access_token"`
	Refresh string   `json:"refresh_token"`
	Expires int64    `json:"expires_in"`
	Scope   []string `json:"scope"`
}

func goodToken(s string) bool {
	return len(s) > 0 && len(s) <= 8192 && strings.IndexFunc(s, func(r rune) bool { return r <= 32 || r == 127 }) < 0
}
func goodWeatherScope(sc []string) bool { return len(sc) == 1 && sc[0] == "read_station" }
func validNetatmoPair(p netatmoPair) bool {
	return goodToken(p.Access) && goodToken(p.Refresh) && p.Access != p.Refresh && !p.ExpiresAt.IsZero() && goodWeatherScope(p.Scope)
}
func netatmoClient() *http.Client {
	return &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// Internal candidate only. No route, no caller-supplied URL, no token return.
// Must be invoked only by an already-authorized broker; production grant and
// runtime identity integration are prerequisites, not implemented by this adapter.
func refreshNetatmo(ctx context.Context, db *sql.DB, keys KeyProvider, scope Scope, clientID, clientSecret string) error {
	return refreshNetatmoWith(ctx, db, keys, scope, clientID, clientSecret, netatmoClient(), netatmoTokenEndpoint, time.Now)
}
func refreshNetatmoWith(ctx context.Context, db *sql.DB, keys KeyProvider, s Scope, clientID, clientSecret string, httpClient *http.Client, endpoint string, now func() time.Time) error {
	if s.Kind != "netatmo_oauth_v1" || s.ServiceIdentifier != "netatmo-weather" || !goodToken(clientID) || !goodToken(clientSecret) {
		return ErrDenied
	}
	store := NewStore(db, keys)
	raw, rev, err := store.ReadReady(ctx, s)
	if err != nil {
		return err
	}
	var old netatmoPair
	if json.Unmarshal(raw, &old) != nil || !validNetatmoPair(old) {
		return ErrInvalid
	}
	if old.ExpiresAt.After(now().Add(60 * time.Second)) {
		return nil
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return ErrUnavailable
	}
	op, err := NewStore(tx, keys).ClaimOAuth(ctx, s, rev)
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	if err = tx.Commit(); err != nil {
		return ErrUnavailable
	}
	return finishNetatmoClaim(ctx, db, keys, s, clientID, clientSecret, httpClient, endpoint, now, old, rev, op)
}

// Called only after a durable claim commits. Must never be called twice for
// one operation, including after indeterminate network/commit outcomes.
func finishNetatmoClaim(ctx context.Context, db *sql.DB, keys KeyProvider, s Scope, clientID, clientSecret string, httpClient *http.Client, endpoint string, now func() time.Time, old netatmoPair, rev int64, op string) error {
	store := NewStore(db, keys)
	// A possibly sent request whose result is not durably stored must not be retried.
	// If independent cleanup fails, refreshing is intentionally left blocked.
	completed := false
	defer func() {
		if !completed {
			cx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = store.MarkUncertain(cx, s, rev, op)
		}
	}()
	body := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {old.Refresh}, "client_id": {clientID}, "client_secret": {clientSecret}}.Encode()
	started := now()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(body))
	if err != nil {
		return errGrantReauthorization
	}
	req.GetBody = nil
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	res, err := httpClient.Do(req)
	if err != nil {
		return errGrantReauthorization
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return errGrantReauthorization
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, 65537))
	if err != nil || len(b) > 65536 {
		return errGrantReauthorization
	}
	var wire netatmoWireResponse
	if json.Unmarshal(b, &wire) != nil || wire.Expires <= 60 || wire.Expires > 10800 || wire.Access == old.Access || wire.Refresh == old.Refresh || !goodWeatherScope(wire.Scope) {
		return errGrantReauthorization
	}
	next := netatmoPair{Access: wire.Access, Refresh: wire.Refresh, ExpiresAt: started.Add(time.Duration(wire.Expires) * time.Second), Scope: wire.Scope}
	if !validNetatmoPair(next) || !next.ExpiresAt.After(now().Add(time.Minute)) {
		return errGrantReauthorization
	}
	sealed, err := json.Marshal(next)
	if err != nil {
		return errGrantReauthorization
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return errGrantReauthorization
	}
	err = NewStore(tx, keys).CompleteOAuth(ctx, s, rev, op, sealed)
	if err != nil {
		_ = tx.Rollback()
		return errGrantReauthorization
	}
	if err = tx.Commit(); err != nil {
		return errGrantReauthorization
	}
	completed = true
	return nil
}
