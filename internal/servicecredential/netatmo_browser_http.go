package servicecredential

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// This is an unmounted, review-only HTTP adapter. It does not register a route,
// alter CORS or load platform credentials automatically. Deployment must wire
// it behind the exact trusted HTTPS origin and native owner session machinery,
// outside access/body logging. It never accepts a vendor app/target from JSON.
const (
	netatmoDisconnectPath = "/api/v1/service/access/netatmo/disconnect"
	netatmoImportPath     = "/api/v1/service/access/netatmo/import"
	netatmoDiscoveryPath  = "/api/v1/service/access/netatmo/discover"
	netatmoStartPath      = "/api/v1/service/access/netatmo/connect"
	netatmoStatusPath     = "/api/v1/service/access/netatmo/status"
	netatmoFinishPath     = "/api/v1/service/access/netatmo/finish"
	netatmoReturnPath     = "/service-access/netatmo-return"
)

type netatmoPolicyEntry struct {
	TenantID     string `json:"tenant_id"`
	AccessID     string `json:"access_id"`
	Station      string `json:"station_id"`
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
}
type netatmoPolicy struct {
	origin  string
	entries map[string]netatmoPolicyEntry
	permit  func(OwnerPrincipal, string) bool
}

func (netatmoPolicy) String() string                    { return "[private Netatmo policy]" }
func (netatmoPolicy) GoString() string                  { return "[private Netatmo policy]" }
func (netatmoPolicy) MarshalJSON() ([]byte, error)      { return nil, ErrDenied }
func (netatmoPolicyEntry) String() string               { return "[private Netatmo entry]" }
func (netatmoPolicyEntry) GoString() string             { return "[private Netatmo entry]" }
func (netatmoPolicyEntry) MarshalJSON() ([]byte, error) { return nil, ErrDenied }
func policyKey(tenant, access string) string            { return tenant + "\x00" + access }
func validPolicyID(s string) bool {
	return len(s) > 0 && len(s) <= 36 && strings.IndexFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-')
	}) < 0
}
func validHTTPSOrigin(s string) bool {
	u, e := url.Parse(s)
	return len(s) <= 512 && e == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.Path == "" && u.RawQuery == "" && u.Fragment == "" && u.Opaque == "" && u.String() == s
}

// Fixed immutable operator-provisioned mapping. Same trust boundary as the
// disk keyring, not public config, voucher or an application input field.
func loadNetatmoPolicy(path string) (*netatmoPolicy, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, ErrUnavailable
	}
	before, e := os.Lstat(path)
	if e != nil || !before.Mode().IsRegular() || (before.Mode().Perm() != 0400 && before.Mode().Perm() != 0600) {
		return nil, ErrUnavailable
	}
	f, e := os.Open(path)
	if e != nil {
		return nil, ErrUnavailable
	}
	defer f.Close()
	after, e := f.Stat()
	if e != nil || !os.SameFile(before, after) || !after.Mode().IsRegular() || (after.Mode().Perm() != 0400 && after.Mode().Perm() != 0600) {
		return nil, ErrUnavailable
	}
	raw, e := io.ReadAll(io.LimitReader(f, 131073))
	if e != nil || len(raw) > 131072 {
		return nil, ErrUnavailable
	}
	defer clear(raw)
	return parseNetatmoPolicy(raw)
}

// Strict decoding: reject duplicate keys anywhere and unknown fields before
// interpreting a secret-bearing config. No input data appears in errors.
func strictJSON(raw []byte, dest any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var walk func(int) error
	walk = func(depth int) error {
		if depth > 12 {
			return ErrInvalid
		}
		t, e := d.Token()
		if e != nil {
			return ErrInvalid
		}
		switch t {
		case json.Delim('{'):
			seen := map[string]bool{}
			for d.More() {
				k, e := d.Token()
				name, ok := k.(string)
				if e != nil || !ok || seen[name] {
					return ErrInvalid
				}
				seen[name] = true
				if e = walk(depth + 1); e != nil {
					return e
				}
			}
			z, e := d.Token()
			if e != nil || z != json.Delim('}') {
				return ErrInvalid
			}
		case json.Delim('['):
			for d.More() {
				if e = walk(depth + 1); e != nil {
					return e
				}
			}
			z, e := d.Token()
			if e != nil || z != json.Delim(']') {
				return ErrInvalid
			}
		}
		return nil
	}
	if e := walk(0); e != nil || d.Decode(new(any)) != io.EOF {
		return ErrInvalid
	}
	strict := json.NewDecoder(bytes.NewReader(raw))
	strict.DisallowUnknownFields()
	if e := strict.Decode(dest); e != nil || strict.Decode(new(any)) != io.EOF {
		return ErrInvalid
	}
	return nil
}
func parseNetatmoPolicy(raw []byte) (*netatmoPolicy, error) {
	var x struct {
		Origin  string               `json:"origin"`
		Entries []netatmoPolicyEntry `json:"entries"`
	}
	if strictJSON(raw, &x) != nil || !validHTTPSOrigin(x.Origin) || len(x.Entries) == 0 || len(x.Entries) > 128 {
		return nil, ErrUnavailable
	}
	out := &netatmoPolicy{origin: x.Origin, entries: map[string]netatmoPolicyEntry{}}
	idUsed := map[string]bool{}
	for _, e := range x.Entries {
		a := netatmoApp{e.ClientID, e.ClientSecret, x.Origin + netatmoReturnPath}
		k := policyKey(e.TenantID, e.AccessID)
		if !validPolicyID(e.TenantID) || !validPolicyID(e.AccessID) || !stationIDPattern.MatchString(e.Station) || !a.valid() || idUsed[e.AccessID] {
			return nil, ErrUnavailable
		}
		idUsed[e.AccessID] = true
		out.entries[k] = e
	}
	return out, nil
}
func (p *netatmoPolicy) resolve(owner OwnerPrincipal, access string) (netatmoPolicyEntry, netatmoApp, error) {
	if p == nil {
		return netatmoPolicyEntry{}, netatmoApp{}, ErrDenied
	}
	if p.permit != nil && !p.permit(owner, "api/v1/service/access") {
		return netatmoPolicyEntry{}, netatmoApp{}, ErrDenied
	}
	e, ok := p.entries[policyKey(owner.TenantID, access)]
	if !ok {
		return netatmoPolicyEntry{}, netatmoApp{}, ErrDenied
	}
	return e, netatmoApp{e.ClientID, e.ClientSecret, p.origin + netatmoReturnPath}, nil
}

// Return a known access exclusively from the current same-session state row.
// The callback cannot supply access ID, tenant, station, redirect or app secret.
func (g *GrantStore) resolveNetatmoReturn(ctx context.Context, owner OwnerPrincipal, session, state string) (string, error) {
	b, e := hex.DecodeString(state)
	if g == nil || g.db == nil || e != nil || len(b) != 32 || state != strings.ToLower(state) {
		return "", ErrDenied
	}
	sh, e := sessionHash(session)
	if e != nil {
		return "", ErrDenied
	}
	tx, e := g.db.BeginTx(ctx, nil)
	if e != nil {
		return "", ErrUnavailable
	}
	defer tx.Rollback()
	if e = lockOwner(ctx, tx, owner); e != nil {
		return "", e
	}
	var access string
	e = tx.QueryRowContext(ctx, `SELECT access_id FROM service_access_netatmo_connect WHERE state_sha256=$1 AND tenant_id=$2 AND issuer_user_id=$3 AND issuer_auth_version=$4 AND session_sha256=$5 AND phase='pending' AND expires_at>clock_timestamp()`, digestString(state), owner.TenantID, owner.UserID, owner.AuthVersion, sh).Scan(&access)
	if e != nil {
		return "", ErrDenied
	}
	if e = tx.Commit(); e != nil {
		return "", ErrUnavailable
	}
	return access, nil
}

type netatmoBrowserHTTP struct {
	auth     browserAuthorization
	policy   *netatmoPolicy
	keys     KeyProvider
	complete func(context.Context, KeyProvider, string, string, string, string, string, netatmoApp) error
}

func newNetatmoBrowserHTTP(auth browserAuthorization, p *netatmoPolicy, keys KeyProvider) *netatmoBrowserHTTP {
	if auth.grants == nil || auth.verifier == nil || p == nil || keys == nil {
		return nil
	}
	return &netatmoBrowserHTTP{auth: auth, policy: p, keys: keys, complete: func(ctx context.Context, keys KeyProvider, token, access, station, state, code string, app netatmoApp) error {
		owner, session, e := auth.verifier.live(ctx, token)
		if e != nil {
			return e
		}
		if _, _, e = p.resolve(owner, access); e != nil {
			return e
		}
		return auth.grants.finishNetatmoConnectChecked(ctx, keys, owner, session, access, station, state, code, app, netatmoClient(), netatmoTokenEndpoint, netatmoStationEndpoint, time.Now, func(cx context.Context) error {
			current, s, e := auth.verifier.live(cx, token)
			if e != nil || current != owner || s != session {
				return ErrDenied
			}
			_, _, e = p.resolve(current, access)
			return e
		})
	}}
}
func (h *netatmoBrowserHTTP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	send := func(code int, v any) { w.WriteHeader(code); _ = json.NewEncoder(w).Encode(v) }
	deny := func() { send(403, map[string]string{"error": "connection unavailable"}) }
	invalid := func() { send(400, map[string]string{"error": "invalid request"}) }
	if h == nil || h.policy == nil || h.complete == nil || r.Method != http.MethodPost || r.URL.RawQuery != "" || r.URL.EscapedPath() != r.URL.Path {
		deny()
		return
	}
	// Exact configured HTTPS origin (not Host or forwarded headers). A browser
	// cannot inject arbitrary Origin or custom headers cross-site, no CORS here.
	if len(r.Header.Values("Origin")) != 1 || r.Header.Get("Origin") != h.policy.origin || len(r.Header.Values("Sec-Fetch-Site")) != 1 || r.Header.Get("Sec-Fetch-Site") != "same-origin" || len(r.Header.Values("x-token")) != 1 || r.Header.Get("Authorization") != "" || r.Header.Get("x-api-key") != "" {
		deny()
		return
	}
	if len(r.Header.Values("Content-Type")) != 1 || r.Header.Get("Content-Type") != "application/json" {
		invalid()
		return
	}
	token := r.Header.Get("x-token")
	owner, session, e := h.auth.verifier.live(r.Context(), token)
	if e != nil {
		deny()
		return
	}
	raw, e := io.ReadAll(io.LimitReader(r.Body, 4097))
	if e != nil || len(raw) > 4096 {
		invalid()
		return
	}
	defer clear(raw)
	switch r.URL.Path {
	case netatmoStartPath, netatmoStatusPath, netatmoDiscoveryPath:
		var body struct {
			AccessID string `json:"access_id"`
		}
		if strictJSON(raw, &body) != nil || !validPolicyID(body.AccessID) {
			invalid()
			return
		}
		entry, app, e := h.policy.resolve(owner, body.AccessID)
		if e != nil {
			deny()
			return
		}
		if r.URL.Path == netatmoDiscoveryPath {
			list, e := h.auth.grants.netatmoDiscovery(r.Context(), owner, body.AccessID, h.policy)
			if e != nil {
				deny()
				return
			}
			send(200, map[string]any{"total": len(list), "list": list})
			return
		}
		if r.URL.Path == netatmoStatusPath {
			status, e := h.auth.status(r.Context(), token, body.AccessID, entry.Station)
			if e != nil {
				deny()
				return
			}
			send(200, status)
			return
		}
		start, e := h.auth.start(r.Context(), token, body.AccessID, entry.Station, app)
		if e != nil {
			if errors.Is(e, ErrConflict) {
				send(409, map[string]string{"error": "connection already active or in progress"})
				return
			}
			deny()
			return
		}
		// Only an explicit browser navigation URL is returned. No secret or raw
		// provider error. Client must navigate without referrer and not log it.
		send(200, map[string]string{"authorize_url": start.location})
		return
	case netatmoDisconnectPath:
		var body struct {
			AccessID string `json:"access_id"`
		}
		if strictJSON(raw, &body) != nil || !validPolicyID(body.AccessID) {
			invalid()
			return
		}
		e := h.auth.grants.disconnectNetatmo(r.Context(), h.keys, owner, body.AccessID, h.policy, func(ctx context.Context) bool {
			v, err := h.auth.verifier.redis.Get(ctx, token).Result()
			return err == nil && v == "1" && owner.ExpiresAt.After(time.Now()) && (h.policy.permit == nil || h.policy.permit(owner, "api/v1/service/access"))
		})
		if e != nil {
			deny()
			return
		}
		send(200, netatmoConnectionStatus{Status: "reauthorization_required", Action: "reconnect", TelemetryMayBeStale: true})
		return
	case netatmoImportPath:
		var body struct {
			AccessID string `json:"access_id"`
			Number   string `json:"device_number"`
		}
		if strictJSON(raw, &body) != nil || !validPolicyID(body.AccessID) || len(body.Number) != 40 {
			invalid()
			return
		}
		if h.policy.permit != nil && !h.policy.permit(owner, "api/v1/device/service/access/batch") {
			deny()
			return
		}
		result, e := h.auth.grants.importNetatmoDevice(r.Context(), owner, body.AccessID, body.Number, h.policy, func(ctx context.Context) bool {
			v, e := h.auth.verifier.redis.Get(ctx, token).Result()
			return e == nil && v == "1" && owner.ExpiresAt.After(time.Now()) && (h.policy.permit == nil || (h.policy.permit(owner, "api/v1/service/access") && h.policy.permit(owner, "api/v1/device/service/access/batch")))
		})
		if e != nil {
			deny()
			return
		}
		send(200, result)
		return
	case netatmoFinishPath:
		var body struct {
			State string `json:"state"`
			Code  string `json:"code"`
		}
		if strictJSON(raw, &body) != nil || body.State == "" || body.Code == "" {
			invalid()
			return
		}
		access, e := h.auth.grants.resolveNetatmoReturn(r.Context(), owner, session, body.State)
		if e != nil {
			deny()
			return
		}
		entry, app, e := h.policy.resolve(owner, access)
		if e != nil {
			deny()
			return
		}
		if e = h.complete(r.Context(), h.keys, token, access, entry.Station, body.State, body.Code, app); e != nil {
			if errors.Is(e, errConnectAgain) {
				send(409, map[string]string{"error": "reauthorization_required", "action": "reconnect"})
				return
			}
			deny()
			return
		}
		send(200, map[string]string{"status": "authorized"})
		return
	default:
		w.WriteHeader(404)
		return
	}
}
