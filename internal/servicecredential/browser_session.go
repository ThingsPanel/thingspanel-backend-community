package servicecredential

import (
	"context"
	"database/sql"
	"time"

	"github.com/golang-jwt/jwt"
	"github.com/redis/go-redis/v9"
)

// BrowserSessionVerifier mirrors the signed native session contract and Redis
// liveness check, without the JWTAuth API-key fallback. It is constructed only
// from the platform's configured native signing key and Redis client. No public
// route, cookies, token issue, auth TTL mutation or token logging here. A future
// route still needs trusted same-origin/CSRF enforcement, an explicit device
// policy and the existing native auth middleware.
type BrowserSessionVerifier struct {
	db    *sql.DB
	redis redis.Cmdable
	key   []byte
}

func NewBrowserSessionVerifier(db *sql.DB, r redis.Cmdable, key []byte) *BrowserSessionVerifier {
	if db == nil || r == nil || len(key) < 32 {
		return nil
	}
	return &BrowserSessionVerifier{db: db, redis: r, key: append([]byte(nil), key...)}
}
func (*BrowserSessionVerifier) String() string               { return "[private browser session verifier]" }
func (*BrowserSessionVerifier) GoString() string             { return "[private browser session verifier]" }
func (*BrowserSessionVerifier) MarshalJSON() ([]byte, error) { return nil, ErrDenied }

type browserClaims struct {
	ID          string `json:"id"`
	TenantID    string `json:"tenant_id"`
	Authority   string `json:"authority"`
	AuthVersion int64  `json:"auth_version"`
	Delegated   bool   `json:"delegated,omitempty"`
	ActorID     string `json:"actor_id,omitempty"`
	jwt.StandardClaims
}

func (v *BrowserSessionVerifier) live(ctx context.Context, token string) (OwnerPrincipal, string, error) {
	var principal OwnerPrincipal
	if v == nil || v.db == nil || v.redis == nil || len(v.key) < 32 || len(token) == 0 || len(token) > 8192 {
		return principal, "", ErrDenied
	}
	claims := browserClaims{AuthVersion: -1}
	parsed, e := (&jwt.Parser{ValidMethods: []string{"HS256"}}).ParseWithClaims(token, &claims, func(*jwt.Token) (interface{}, error) { return v.key, nil })
	if e != nil || !parsed.Valid || claims.Delegated || claims.ActorID != "" || claims.Id == "" || claims.ID == "" || claims.TenantID == "" || claims.Authority != "TENANT_ADMIN" || claims.AuthVersion < 0 || claims.ExpiresAt <= time.Now().Unix() {
		return principal, "", ErrDenied
	}
	if r, e := v.redis.Get(ctx, token).Result(); e != nil || r != "1" {
		return principal, "", ErrDenied
	}
	principal = OwnerPrincipal{UserID: claims.ID, TenantID: claims.TenantID, Authority: claims.Authority, AuthVersion: claims.AuthVersion, ExpiresAt: time.Unix(claims.ExpiresAt, 0)}
	tx, e := v.db.BeginTx(ctx, nil)
	if e != nil {
		return OwnerPrincipal{}, "", ErrUnavailable
	}
	defer tx.Rollback()
	if e = lockOwner(ctx, tx, principal); e != nil {
		return OwnerPrincipal{}, "", e
	}
	if e = tx.Commit(); e != nil {
		return OwnerPrincipal{}, "", ErrUnavailable
	}
	// The digest binds the exact same signed session even if another token shares
	// owner/version. A rotated/logout session cannot finish the earlier attempt.
	return principal, digestString(token), nil
}

// browserAuthorization is intentionally package-private; a route-level app and
// station resolver is required before it can be invoked from user requests.
// The verified token stays only in memory, never persisted in flow state.
type browserAuthorization struct {
	verifier *BrowserSessionVerifier
	grants   *GrantStore
}

func (a browserAuthorization) start(ctx context.Context, token, access, station string, app netatmoApp) (netatmoStart, error) {
	owner, s, e := a.verifier.live(ctx, token)
	if e != nil {
		return netatmoStart{}, e
	}
	return a.grants.beginNetatmoConnect(ctx, owner, s, access, station, app)
}
func (a browserAuthorization) status(ctx context.Context, token, access, station string) (netatmoConnectionStatus, error) {
	owner, _, e := a.verifier.live(ctx, token)
	if e != nil {
		return netatmoConnectionStatus{}, e
	}
	return a.grants.netatmoStatus(ctx, owner, access, station)
}
func (a browserAuthorization) finish(ctx context.Context, keys KeyProvider, token, access, station, state, code string, app netatmoApp) error {
	owner, s, e := a.verifier.live(ctx, token)
	if e != nil {
		return e
	}
	recheck := func(cx context.Context) error {
		current, session, e := a.verifier.live(cx, token)
		if e != nil || current != owner || session != s {
			return ErrDenied
		}
		return nil
	}
	return a.grants.finishNetatmoConnectChecked(ctx, keys, owner, s, access, station, state, code, app, netatmoClient(), netatmoTokenEndpoint, netatmoStationEndpoint, time.Now, recheck)
}
