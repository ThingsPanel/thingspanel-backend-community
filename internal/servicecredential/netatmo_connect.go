package servicecredential

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// Review-only browser authorization coordinator. The caller MUST be an actual
// authenticated native user/session, with CSRF protection and authorized access
// and station policy. Do not register this as an HTTP route or take an app,
// station or owner from the callback query; those come from server-side policy.
// The provider redirects the user's browser to this installation's registered
// HTTPS callback; no public cloud webhook or separate HA/Gladys is required.
const (
	netatmoAuthorizeEndpoint = "https://api.netatmo.com/oauth2/authorize"
	netatmoStationEndpoint   = "https://api.netatmo.com/api/getstationsdata"
	netatmoConnectTTL        = 5 * time.Minute
)

var stationIDPattern = regexp.MustCompile(`^[0-9a-f]{2}(:[0-9a-f]{2}){5}$`)
var errConnectAgain = errors.New("authorization incomplete; reconnect required")

// App is read from protected operator configuration, not an access voucher or
// a URL supplied by a browser. Secret is not stored in flow state or URL.
type netatmoApp struct{ ClientID, ClientSecret, RedirectURI string }

func (netatmoApp) String() string               { return "[private Netatmo application]" }
func (netatmoApp) GoString() string             { return "[private Netatmo application]" }
func (netatmoApp) MarshalJSON() ([]byte, error) { return nil, ErrDenied }
func (a netatmoApp) valid() bool {
	u, e := url.Parse(a.RedirectURI)
	return goodToken(a.ClientID) && len(a.ClientID) <= 256 && goodToken(a.ClientSecret) && len(a.ClientSecret) <= 1024 && len(a.RedirectURI) <= 2048 && e == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.Path != "" && u.RawQuery == "" && u.Fragment == "" && u.Opaque == "" && u.String() == a.RedirectURI
}
func digestString(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }
func (a netatmoApp) fingerprint() string {
	b, _ := json.Marshal([]string{a.ClientID, a.RedirectURI})
	return digestString(string(b))
}
func sessionHash(session string) (string, error) {
	if len(session) < 16 || !goodToken(session) || len(session) > 256 {
		return "", ErrDenied
	}
	return digestString(session), nil
}

// A caller must never log or serialize this result as an ordinary API payload.
// A dedicated browser handler may set Location to the exact provider URL with
// no-store and no-referrer. Authorization codes and state are never logged.
type netatmoStart struct{ location string }

func (netatmoStart) String() string               { return "[private browser redirect]" }
func (netatmoStart) GoString() string             { return "[private browser redirect]" }
func (netatmoStart) MarshalJSON() ([]byte, error) { return nil, ErrDenied }

type netatmoSnapshot struct {
	s        Scope
	id       RuntimeIdentity
	revision int64
	status   string
}

// Lock current native owner then the exact access and healthy managed runtime.
// Credentials may be missing for a first connection. Never choose a different
// installation or move an existing service-access row to another tenant.
func lockNetatmoConnect(ctx context.Context, tx *sql.Tx, owner OwnerPrincipal, access string) (netatmoSnapshot, error) {
	var n netatmoSnapshot
	if e := lockOwner(ctx, tx, owner); e != nil {
		return n, e
	}
	n.s.Kind = "netatmo_oauth_v1"
	e := tx.QueryRowContext(ctx, `SELECT a.tenant_id,a.id,p.id,p.service_identifier,r.instance_id,r.plugin_instance,r.tenant_id,r.generation
 FROM service_access a JOIN service_plugins p ON p.id=a.service_plugin_id
 JOIN plugin_installations i ON i.plugin_id=p.service_identifier AND i.tenant_id=''
 JOIN plugin_runtime_identities r ON r.plugin_instance=i.plugin_id AND r.tenant_id=i.tenant_id AND r.generation=i.generation AND r.service_identifier=p.service_identifier
 WHERE a.id=$1 AND a.tenant_id=$2 AND p.service_identifier='netatmo-weather' AND p.service_type=2
 AND i.state='enabled' AND i.desired='enabled' AND i.health='ok' AND r.revoked_at IS NULL AND r.expires_at>clock_timestamp()
 FOR UPDATE OF a,p,i,r`, access, owner.TenantID).Scan(&n.s.TenantID, &n.s.AccessID, &n.s.ServicePluginID, &n.s.ServiceIdentifier, &n.id.InstanceID, &n.id.PluginInstance, &n.id.TenantID, &n.id.Generation)
	n.id.ServiceIdentifier = n.s.ServiceIdentifier
	if e != nil || !n.s.valid() {
		return n, ErrDenied
	}
	var newer bool
	var expires time.Time
	if e = tx.QueryRowContext(ctx, `SELECT r.expires_at,EXISTS(SELECT 1 FROM plugin_runtime_identities WHERE tenant_id=r.tenant_id AND plugin_instance=r.plugin_instance AND generation>r.generation) FROM plugin_runtime_identities r WHERE instance_id=$1 AND revoked_at IS NULL AND expires_at>clock_timestamp()`, n.id.InstanceID).Scan(&expires, &newer); e != nil || newer {
		return n, ErrDenied
	}
	e = tx.QueryRowContext(ctx, `SELECT revision,state FROM service_access_credentials WHERE `+scopeWhere+` FOR UPDATE`, scopeArgs(n.s)...).Scan(&n.revision, &n.status)
	if errors.Is(e, sql.ErrNoRows) {
		n.status = "missing"
		return n, nil
	}
	if e != nil {
		return n, ErrUnavailable
	}
	return n, nil
}

// A healthy existing credential is never silently replaced by Connect. An
// explicitly authorized revoke or uncertain-refresh fence is required first.
// This avoids a concurrent refresh and authorization code exchange invalidating
// the prior provider token without knowing which remote operation won.
func connectable(status string) bool {
	return status == "missing" || status == "reauthorize" || status == "revoked"
}

func (g *GrantStore) beginNetatmoConnect(ctx context.Context, owner OwnerPrincipal, session, access, station string, app netatmoApp) (netatmoStart, error) {
	var out netatmoStart
	sh, e := sessionHash(session)
	if g == nil || g.db == nil || e != nil || access == "" || !stationIDPattern.MatchString(station) || !app.valid() {
		return out, ErrDenied
	}
	tx, e := g.db.BeginTx(ctx, nil)
	if e != nil {
		return out, ErrUnavailable
	}
	defer tx.Rollback()
	n, e := lockNetatmoConnect(ctx, tx, owner, access)
	if e != nil {
		return out, e
	}
	if !connectable(n.status) {
		return out, ErrConflict
	}
	var now time.Time
	if e = tx.QueryRowContext(ctx, "SELECT clock_timestamp()").Scan(&now); e != nil {
		return out, ErrUnavailable
	}
	exp := now.Add(netatmoConnectTTL)
	if owner.ExpiresAt.Before(exp) {
		exp = owner.ExpiresAt
	}
	if !exp.After(now) {
		return out, ErrDenied
	}
	var random [32]byte
	if _, e = rand.Read(random[:]); e != nil {
		return out, ErrUnavailable
	}
	state := hex.EncodeToString(random[:])
	hash := digestString(state)
	// An in-flight exchange blocks a new attempt until it finishes or expires.
	// A fresh pending attempt supersedes stale pending state; a late prior
	// response can never mutate new credentials because its hash is no longer live.
	res, e := tx.ExecContext(ctx, `INSERT INTO service_access_netatmo_connect(access_id,tenant_id,service_plugin_id,issuer_user_id,issuer_auth_version,session_sha256,state_sha256,app_sha256,target_station,instance_id,generation,credential_revision,phase,expires_at)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,'pending',$13)
 ON CONFLICT(access_id) DO UPDATE SET issuer_user_id=excluded.issuer_user_id,issuer_auth_version=excluded.issuer_auth_version,session_sha256=excluded.session_sha256,state_sha256=excluded.state_sha256,app_sha256=excluded.app_sha256,target_station=excluded.target_station,instance_id=excluded.instance_id,generation=excluded.generation,credential_revision=excluded.credential_revision,phase='pending',authorized_revision=NULL,expires_at=excluded.expires_at
 WHERE service_access_netatmo_connect.tenant_id=excluded.tenant_id AND service_access_netatmo_connect.service_plugin_id=excluded.service_plugin_id AND service_access_netatmo_connect.target_station=excluded.target_station AND (service_access_netatmo_connect.phase<>'exchanging' OR service_access_netatmo_connect.expires_at<=clock_timestamp())`, n.s.AccessID, n.s.TenantID, n.s.ServicePluginID, owner.UserID, owner.AuthVersion, sh, hash, app.fingerprint(), station, n.id.InstanceID, n.id.Generation, n.revision, exp)
	if e != nil {
		return out, ErrUnavailable
	}
	if k, e := res.RowsAffected(); e != nil || k != 1 {
		return out, ErrConflict
	}
	if e = tx.Commit(); e != nil {
		return out, ErrUnavailable
	}
	q := url.Values{"response_type": {"code"}, "client_id": {app.ClientID}, "redirect_uri": {app.RedirectURI}, "scope": {"read_station"}, "state": {state}}
	out.location = netatmoAuthorizeEndpoint + "?" + q.Encode()
	return out, nil
}

// netatmoConnectionStatus projects one owner-authorized access for the UI.
// The indicator is credential status only: it never declares a physical device
// online or changes historical telemetry. It returns no provider token, state,
// code, station identity, callback URL, raw provider error or owner session.
type netatmoConnectionStatus struct {
	Status              string `json:"status"`
	Action              string `json:"action,omitempty"`
	TelemetryMayBeStale bool   `json:"telemetry_may_be_stale"`
}

func (g *GrantStore) netatmoStatus(ctx context.Context, owner OwnerPrincipal, access, station string) (netatmoConnectionStatus, error) {
	var out netatmoConnectionStatus
	if g == nil || g.db == nil || !stationIDPattern.MatchString(station) {
		return out, ErrDenied
	}
	tx, e := g.db.BeginTx(ctx, nil)
	if e != nil {
		return out, ErrUnavailable
	}
	defer tx.Rollback()
	n, e := lockNetatmoConnect(ctx, tx, owner, access)
	if e != nil {
		return out, e
	}
	var phase, target string
	var expiry time.Time
	var now time.Time
	e = tx.QueryRowContext(ctx, `SELECT phase,target_station,expires_at,clock_timestamp() FROM service_access_netatmo_connect WHERE access_id=$1 AND tenant_id=$2 AND service_plugin_id=$3`, n.s.AccessID, n.s.TenantID, n.s.ServicePluginID).Scan(&phase, &target, &expiry, &now)
	if e != nil && !errors.Is(e, sql.ErrNoRows) {
		return out, ErrUnavailable
	}
	if e == nil && target != station {
		return out, ErrDenied
	}
	// A process crash can leave a committed provider refresh claim ambiguous.
	// The exact native owner status operation may fence ONLY an old claim; do
	// not steal or retry it, and never delete the device or its history.
	if n.status == "refreshing" {
		res, err := tx.ExecContext(ctx, `UPDATE service_access_credentials SET revision=revision+1,ciphertext=NULL,state='reauthorize',operation_id=NULL,claimed_at=NULL,updated_at=clock_timestamp() WHERE `+scopeWhere+` AND state='refreshing' AND revision=$6 AND revision<9223372036854775807 AND claimed_at<clock_timestamp()-interval '2 minutes'`, args(n.s, n.revision)...)
		if err != nil {
			return out, ErrUnavailable
		}
		count, err := res.RowsAffected()
		if err != nil || count > 1 {
			return out, ErrUnavailable
		}
		if count == 1 {
			n.status = "reauthorize"
		}
	}
	switch {
	case n.status == "ready":
		out = netatmoConnectionStatus{Status: "authorized"}
	case n.status == "refreshing":
		out = netatmoConnectionStatus{Status: "refreshing", TelemetryMayBeStale: true}
	case e == nil && (phase == "pending" || phase == "exchanging") && expiry.After(now):
		out = netatmoConnectionStatus{Status: "connecting", TelemetryMayBeStale: true}
	case n.status == "missing" && errors.Is(e, sql.ErrNoRows):
		out = netatmoConnectionStatus{Status: "not_connected", Action: "connect", TelemetryMayBeStale: true}
	default:
		out = netatmoConnectionStatus{Status: "reauthorization_required", Action: "reconnect", TelemetryMayBeStale: true}
	}
	if e = tx.Commit(); e != nil {
		return netatmoConnectionStatus{}, ErrUnavailable
	}
	return out, nil
}

// Strict state and exact authenticated session and server-approved station. Code
// exchange is at most once, before any potentially observable external request.
// Failures never replay a code, never create a second access, and never wipe old
// binding/history. The UI should require a fresh Connect on any ambiguous result.
func (g *GrantStore) finishNetatmoConnectChecked(ctx context.Context, keys KeyProvider, owner OwnerPrincipal, session, access, station, state, code string, app netatmoApp, h *http.Client, tokenEndpoint, stationEndpoint string, clock func() time.Time, recheck func(context.Context) error) error {
	sh, e := sessionHash(session)
	b, e2 := hex.DecodeString(state)
	if recheck == nil || g == nil || g.db == nil || keys == nil || e != nil || e2 != nil || len(b) != 32 || state != strings.ToLower(state) || !goodToken(code) || len(code) > 2048 || !stationIDPattern.MatchString(station) || !app.valid() {
		return ErrDenied
	}
	hash := digestString(state)
	if e = recheck(ctx); e != nil {
		return ErrDenied
	}
	claim, e := g.db.BeginTx(ctx, nil)
	if e != nil {
		return ErrUnavailable
	}
	defer claim.Rollback()
	n, e := lockNetatmoConnect(ctx, claim, owner, access)
	if e != nil {
		return e
	}
	if !connectable(n.status) {
		return ErrConflict
	}
	const match = `access_id=$1 AND tenant_id=$2 AND service_plugin_id=$3 AND issuer_user_id=$4 AND issuer_auth_version=$5 AND session_sha256=$6 AND state_sha256=$7 AND app_sha256=$8 AND target_station=$9 AND instance_id=$10 AND generation=$11 AND credential_revision=$12 AND expires_at>clock_timestamp()`
	params := []any{n.s.AccessID, n.s.TenantID, n.s.ServicePluginID, owner.UserID, owner.AuthVersion, sh, hash, app.fingerprint(), station, n.id.InstanceID, n.id.Generation, n.revision}
	r, e := claim.ExecContext(ctx, `UPDATE service_access_netatmo_connect SET phase='exchanging' WHERE `+match+` AND phase='pending'`, params...)
	if e != nil {
		return ErrUnavailable
	}
	if k, e := r.RowsAffected(); e != nil || k != 1 {
		return ErrDenied
	}
	if e = claim.Commit(); e != nil {
		return ErrUnavailable
	}
	done := false
	defer func() {
		if !done {
			cx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, _ = g.db.ExecContext(cx, `UPDATE service_access_netatmo_connect SET phase='finished' WHERE access_id=$1 AND state_sha256=$2 AND phase='exchanging'`, access, hash)
		}
	}()
	if e = recheck(ctx); e != nil {
		return errConnectAgain
	}
	pair, e := exchangeNetatmoCode(ctx, h, tokenEndpoint, app, code, clock)
	if e != nil {
		return errConnectAgain
	}
	if e = confirmNetatmoStation(ctx, h, stationEndpoint, station, pair.Access); e != nil {
		return errConnectAgain
	}
	if e = recheck(ctx); e != nil {
		return errConnectAgain
	}
	final, e := g.db.BeginTx(ctx, nil)
	if e != nil {
		return errConnectAgain
	}
	defer final.Rollback()
	latest, e := lockNetatmoConnect(ctx, final, owner, access)
	if e != nil || latest != n {
		return errConnectAgain
	}
	var ok string
	if e = final.QueryRowContext(ctx, `SELECT phase FROM service_access_netatmo_connect WHERE `+match+` AND phase='exchanging' FOR UPDATE`, params...).Scan(&ok); e != nil {
		return errConnectAgain
	}
	body, e := json.Marshal(pair)
	if e != nil {
		return errConnectAgain
	}
	defer clear(body)
	if e = NewStore(final, keys).Provision(ctx, n.s, n.revision, body); e != nil {
		return errConnectAgain
	}
	r, e = final.ExecContext(ctx, `UPDATE service_access_netatmo_connect SET phase='authorized',authorized_revision=credential_revision+1 WHERE `+match+` AND phase='exchanging'`, params...)
	if e != nil {
		return errConnectAgain
	}
	if k, e := r.RowsAffected(); e != nil || k != 1 {
		return errConnectAgain
	}
	if e = final.Commit(); e != nil {
		return errConnectAgain
	}
	done = true
	return nil
}
func exchangeNetatmoCode(ctx context.Context, h *http.Client, endpoint string, app netatmoApp, code string, clock func() time.Time) (netatmoPair, error) {
	var out netatmoPair
	data := url.Values{"grant_type": {"authorization_code"}, "client_id": {app.ClientID}, "client_secret": {app.ClientSecret}, "code": {code}, "redirect_uri": {app.RedirectURI}, "scope": {"read_station"}}
	at := clock()
	req, e := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(data.Encode()))
	if e != nil {
		return out, errConnectAgain
	}
	req.GetBody = nil
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, e := h.Do(req)
	if e != nil {
		return out, errConnectAgain
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return out, errConnectAgain
	}
	body, e := io.ReadAll(io.LimitReader(resp.Body, 65537))
	if e != nil || len(body) > 65536 {
		return out, errConnectAgain
	}
	defer clear(body)
	var wire netatmoWireResponse
	if json.Unmarshal(body, &wire) != nil || wire.Expires <= 60 || wire.Expires > 10800 || !goodWeatherScope(wire.Scope) {
		return out, errConnectAgain
	}
	out = netatmoPair{wire.Access, wire.Refresh, at.Add(time.Duration(wire.Expires) * time.Second), wire.Scope}
	if !validNetatmoPair(out) || !out.ExpiresAt.After(clock().Add(time.Minute)) {
		return netatmoPair{}, errConnectAgain
	}
	return out, nil
}
func confirmNetatmoStation(ctx context.Context, h *http.Client, endpoint, station, token string) error {
	u, e := url.Parse(endpoint)
	if e != nil {
		return errConnectAgain
	}
	q := u.Query()
	q.Set("device_id", station)
	q.Set("get_favorites", "false")
	u.RawQuery = q.Encode()
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if e != nil {
		return errConnectAgain
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	resp, e := h.Do(req)
	if e != nil {
		return errConnectAgain
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return errConnectAgain
	}
	raw, e := io.ReadAll(io.LimitReader(resp.Body, 2<<20+1))
	if e != nil || len(raw) > 2<<20 {
		return errConnectAgain
	}
	defer clear(raw)
	var out struct {
		Status string `json:"status"`
		Body   struct {
			Devices []struct {
				ID       string `json:"_id"`
				Type     string `json:"type"`
				ReadOnly bool   `json:"read_only"`
				Favorite bool   `json:"favorite"`
			} `json:"devices"`
		} `json:"body"`
	}
	if json.Unmarshal(raw, &out) != nil || out.Status != "ok" {
		return errConnectAgain
	}
	count := 0
	for _, d := range out.Body.Devices {
		if strings.ToLower(d.ID) == station {
			if d.Type != "NAMain" || d.ReadOnly || d.Favorite {
				return errConnectAgain
			}
			count++
		}
	}
	if count != 1 {
		return errConnectAgain
	}
	return nil
}
