package servicecredential

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"project/internal/pluginidentity"
)

const netatmoRuntimeListPath = "/api/v1/plugin/netatmo/bindings"
const netatmoRuntimePollPath = "/api/v1/plugin/netatmo/poll"

// Dedicated internal-only runtime API, mounted only by the opt-in review profile.
// The normal managed plugin identity implementation authenticates the bearer;
// tenant, service, runtime generation, access and station are never from JSON.
type runtimeAuthenticator interface {
	Authenticate(string, time.Time) (*pluginidentity.Identity, error)
}
type netatmoRuntimeHTTP struct {
	grants   *GrantStore
	policy   *netatmoPolicy
	keys     KeyProvider
	identity runtimeAuthenticator
	poll     func(context.Context, KeyProvider, RuntimeIdentity, string, *netatmoPolicy) (netatmoReadings, error)
}
type netatmoBinding struct {
	DeviceID    string `json:"device_id"`
	AccessToken string `json:"mqtt_username"`
}

func (netatmoBinding) String() string   { return "[private runtime binding]" }
func (netatmoBinding) GoString() string { return "[private runtime binding]" }
func newNetatmoRuntimeHTTP(g *GrantStore, p *netatmoPolicy, keys KeyProvider, identity runtimeAuthenticator) *netatmoRuntimeHTTP {
	if g == nil || p == nil || keys == nil || identity == nil {
		return nil
	}
	return &netatmoRuntimeHTTP{g, p, keys, identity, g.pollNetatmo}
}

// Enumerate only actual authorized, active, bound Netatmo devices, using each
// row's exact private policy/credential lock. Only the existing device MQTT
// username is returned, never access voucher, provider token or location.
func (g *GrantStore) listNetatmoBindings(ctx context.Context, id RuntimeIdentity, p *netatmoPolicy) ([]netatmoBinding, error) {
	if g == nil || g.db == nil || p == nil || id.PluginInstance != "netatmo-weather" || id.ServiceIdentifier != "netatmo-weather" || id.TenantID != "" {
		return nil, ErrDenied
	}
	// Explicitly re-check runtime even for empty list; an expired identity may not
	// use even the listing endpoint, independent of normal middleware.
	var active, ready bool
	e := g.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM plugin_runtime_identities r JOIN plugin_installations i ON i.plugin_id=r.plugin_instance AND i.tenant_id=r.tenant_id WHERE r.instance_id=$1 AND r.plugin_instance=$2 AND r.service_identifier=$2 AND r.tenant_id='' AND r.generation=$3 AND r.revoked_at IS NULL AND r.expires_at>clock_timestamp() AND i.generation=r.generation AND i.desired='enabled' AND i.state IN ('installing','enabled') AND NOT EXISTS(SELECT 1 FROM plugin_runtime_identities newer WHERE newer.plugin_instance=r.plugin_instance AND newer.tenant_id=r.tenant_id AND newer.generation>r.generation)), EXISTS(SELECT 1 FROM plugin_installations i WHERE i.plugin_id=$2 AND i.tenant_id='' AND i.generation=$3 AND i.desired='enabled' AND i.state='enabled' AND i.health='ok')`, id.InstanceID, id.ServiceIdentifier, id.Generation).Scan(&active, &ready)
	if e != nil {
		return nil, ErrUnavailable
	}
	if !active {
		return nil, ErrDenied
	}
	// The Agent can start the process before marking installation healthy.
	// This is not an authorization grant: return no binding until health and
	// installation state pass. A 503 allows the SDK to recover; a 403 (actual
	// revoked/stale/disabled identity) still permanently stops reconciliation.
	if !ready {
		return nil, ErrUnavailable
	}
	rows, e := g.db.QueryContext(ctx, `SELECT d.id FROM devices d JOIN service_access_netatmo_binding b ON b.device_id=d.id AND b.access_id=d.service_access_id AND b.tenant_id=d.tenant_id JOIN service_access a ON a.id=d.service_access_id AND a.tenant_id=d.tenant_id JOIN service_plugins p ON p.id=a.service_plugin_id AND p.service_identifier='netatmo-weather' AND p.service_type=2 WHERE d.access_way='B' AND d.is_enabled='enabled' AND d.activate_flag='active' ORDER BY d.id LIMIT 257`)
	if e != nil {
		return nil, ErrUnavailable
	}
	var ids []string
	for rows.Next() {
		var device string
		if e = rows.Scan(&device); e != nil {
			rows.Close()
			return nil, ErrUnavailable
		}
		ids = append(ids, device)
	}
	e = rows.Err()
	rows.Close()
	if e != nil || len(ids) > 256 {
		return nil, ErrUnavailable
	}
	out := []netatmoBinding{}
	for _, device := range ids {
		tx, e := g.db.BeginTx(ctx, nil)
		if e != nil {
			return nil, ErrUnavailable
		}
		n, e := lockNetatmoPoll(ctx, tx, id, device, p)
		if e != nil {
			tx.Rollback()
			continue
		}
		var voucher string
		e = tx.QueryRowContext(ctx, "SELECT voucher FROM devices WHERE id=$1 AND tenant_id=$2 AND service_access_id=$3", device, n.s.TenantID, n.s.AccessID).Scan(&voucher)
		if e != nil {
			tx.Rollback()
			continue
		}
		var v struct {
			Username string `json:"username"`
		}
		if strictJSON([]byte(voucher), &v) != nil || !goodToken(v.Username) || len(v.Username) > 128 {
			tx.Rollback()
			continue
		}
		if e = tx.Commit(); e != nil {
			return nil, ErrUnavailable
		}
		out = append(out, netatmoBinding{device, v.Username})
	}
	return out, nil
}
func (h *netatmoRuntimeHTTP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	send := func(code int, v any) { w.WriteHeader(code); _ = json.NewEncoder(w).Encode(v) }
	deny := func() { send(403, map[string]string{"error": "managed runtime authorization unavailable"}) }
	if h == nil || h.identity == nil || h.poll == nil || r.Method != http.MethodPost || r.URL.RawQuery != "" || r.URL.EscapedPath() != r.URL.Path || len(r.Header.Values("Authorization")) != 1 || r.Header.Get("x-token") != "" || r.Header.Get("x-api-key") != "" || r.Header.Get("Origin") != "" || len(r.Header.Values("Content-Type")) != 1 || r.Header.Get("Content-Type") != "application/json" {
		deny()
		return
	}
	raw, found := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !found || raw == "" {
		deny()
		return
	}
	authenticated, e := h.identity.Authenticate(raw, time.Now())
	if e != nil || authenticated == nil || authenticated.ServiceIdentifier != "netatmo-weather" || authenticated.PluginInstance != "netatmo-weather" || authenticated.TenantID != "" {
		deny()
		return
	}
	id := RuntimeIdentity{authenticated.InstanceID, authenticated.PluginInstance, authenticated.ServiceIdentifier, authenticated.TenantID, authenticated.Generation}
	body, e := io.ReadAll(io.LimitReader(r.Body, 1025))
	if e != nil || len(body) > 1024 {
		send(400, map[string]string{"error": "invalid request"})
		return
	}
	defer clear(body)
	switch r.URL.Path {
	case netatmoRuntimeListPath:
		var input struct{}
		if strictJSON(body, &input) != nil || strings.TrimSpace(string(body)) == "null" {
			send(400, map[string]string{"error": "invalid request"})
			return
		}
		rows, e := h.grants.listNetatmoBindings(r.Context(), id, h.policy)
		if errors.Is(e, ErrUnavailable) {
			send(503, map[string]string{"error": "managed runtime temporarily unavailable"})
			return
		}
		if e != nil {
			deny()
			return
		}
		send(200, map[string]any{"data": rows})
	case netatmoRuntimePollPath:
		var input struct {
			DeviceID string `json:"device_id"`
		}
		if strictJSON(body, &input) != nil || !validPolicyID(input.DeviceID) {
			send(400, map[string]string{"error": "invalid request"})
			return
		}
		result, e := h.poll(r.Context(), h.keys, id, input.DeviceID, h.policy)
		if e != nil {
			if errors.Is(e, errNewGrantRequired) {
				send(409, map[string]string{"errorCode": "NETATMO_CREDENTIAL_ROTATED"})
				return
			}
			deny()
			return
		}
		send(200, map[string]any{"data": result})
	default:
		send(404, map[string]string{"error": "not found"})
	}
}
