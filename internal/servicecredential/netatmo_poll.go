package servicecredential

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Poll is a private broker operation, separate from interactive Connect and
// its one-use grants. A completed, durable owner consent row is required for
// background telemetry; the user need not keep their browser open. The caller
// must be an authenticated managed Netatmo identity (never JSON parameters).
// Credential material stays inside the broker. No public endpoint or SDK
// registration, no arbitrary access list, no provider token returned.
type netatmoReadings struct {
	ObservedAt time.Time          `json:"observed_at"`
	Values     map[string]float64 `json:"values"`
}
type netatmoPollSnapshot struct {
	s        Scope
	owner    OwnerPrincipal
	rev      int64
	station  string
	app      netatmoApp
	device   string
	identity RuntimeIdentity
}

func netatmoExternalNumber(station string) string {
	sum := sha256.Sum256([]byte(station))
	return "netatmo-" + hex.EncodeToString(sum[:16])
}
func lockNetatmoPoll(ctx context.Context, tx *sql.Tx, id RuntimeIdentity, device string, policy *netatmoPolicy) (netatmoPollSnapshot, error) {
	var n netatmoPollSnapshot
	if ctx == nil || tx == nil || !validPolicyID(device) || id.ServiceIdentifier != "netatmo-weather" || id.PluginInstance != "netatmo-weather" || id.TenantID != "" || policy == nil {
		return n, ErrDenied
	}
	// Resolve exact current enrolled access and durable consenting owner from the
	// actual device ID; never accept a requested tenant, access or station.
	n.s.Kind = "netatmo_oauth_v1"
	n.s.ServiceIdentifier = "netatmo-weather"
	e := tx.QueryRowContext(ctx, `SELECT a.tenant_id,a.id,p.id,c.issuer_user_id,c.issuer_auth_version,c.target_station
 FROM devices d JOIN service_access_netatmo_binding b ON b.device_id=d.id AND b.access_id=d.service_access_id AND b.tenant_id=d.tenant_id AND b.external_number=d.protocol_config->>'device_number'
 JOIN service_access a ON a.id=d.service_access_id AND a.tenant_id=d.tenant_id
 JOIN service_plugins p ON p.id=a.service_plugin_id AND p.service_identifier='netatmo-weather' AND p.service_type=2
 JOIN service_access_netatmo_connect c ON c.access_id=a.id AND c.tenant_id=a.tenant_id AND c.service_plugin_id=p.id AND c.phase='authorized'
 WHERE d.id=$1 AND d.access_way='B' AND d.is_enabled='enabled' AND d.activate_flag='active'`, device).Scan(&n.s.TenantID, &n.s.AccessID, &n.s.ServicePluginID, &n.owner.UserID, &n.owner.AuthVersion, &n.station)
	if e != nil || !n.s.valid() {
		return n, ErrDenied
	}
	n.owner.TenantID = n.s.TenantID
	n.owner.Authority = "TENANT_ADMIN"
	// Explicitly persistent consent is independent of the browser session expiry;
	// the consenting account must still have identical active role/version.
	n.owner.ExpiresAt = time.Now().Add(time.Minute)
	if e = lockOwner(ctx, tx, n.owner); e != nil {
		return n, e
	}
	rev, _, e := lockGrantScope(ctx, tx, id, n.s)
	if e != nil {
		return n, e
	}
	n.rev = rev
	n.identity = id
	n.device = device
	entry, app, e := policy.resolve(n.owner, n.s.AccessID)
	if e != nil || entry.Station != n.station {
		return n, ErrDenied
	}
	n.app = app
	var ext, number, storedApp string
	var consentRev int64
	e = tx.QueryRowContext(ctx, `SELECT COALESCE(d.protocol_config->>'device_number',''),d.device_number,c.app_sha256,c.authorized_revision
 FROM devices d JOIN service_access_netatmo_binding b ON b.device_id=d.id AND b.access_id=d.service_access_id AND b.tenant_id=d.tenant_id AND b.external_number=d.protocol_config->>'device_number'
 JOIN service_access_netatmo_connect c ON c.access_id=d.service_access_id
 WHERE d.id=$1 AND d.service_access_id=$2 AND d.tenant_id=$3 AND d.access_way='B' AND d.is_enabled='enabled' AND d.activate_flag='active'
 AND c.tenant_id=$3 AND c.service_plugin_id=$4 AND c.issuer_user_id=$5 AND c.issuer_auth_version=$6 AND c.target_station=$7 AND c.phase='authorized'
 FOR UPDATE OF d,b,c`, device, n.s.AccessID, n.s.TenantID, n.s.ServicePluginID, n.owner.UserID, n.owner.AuthVersion, n.station).Scan(&ext, &number, &storedApp, &consentRev)
	if e != nil || storedApp != app.fingerprint() || consentRev > rev {
		return n, ErrDenied
	}
	// Exact external station identity from the connector and the current
	// platform's namespaced device number. No legacy ambiguous fallback.
	expect := netatmoExternalNumber(n.station)
	if ext != expect || number != netatmoDeviceNumber(n.s.TenantID, n.s.AccessID, expect) {
		return n, ErrDenied
	}
	return n, nil
}
func (g *GrantStore) pollNetatmo(ctx context.Context, keys KeyProvider, id RuntimeIdentity, device string, policy *netatmoPolicy) (netatmoReadings, error) {
	return g.pollNetatmoWith(ctx, keys, id, device, policy, netatmoClient(), netatmoTokenEndpoint, netatmoStationEndpoint, time.Now)
}
func (g *GrantStore) pollNetatmoWith(ctx context.Context, keys KeyProvider, id RuntimeIdentity, device string, policy *netatmoPolicy, h *http.Client, tokenEndpoint, stationEndpoint string, clock func() time.Time) (netatmoReadings, error) {
	var empty netatmoReadings
	if g == nil || g.db == nil || keys == nil {
		return empty, ErrDenied
	}
	tx, e := g.db.BeginTx(ctx, nil)
	if e != nil {
		return empty, ErrUnavailable
	}
	defer tx.Rollback()
	n, e := lockNetatmoPoll(ctx, tx, id, device, policy)
	if e != nil {
		return empty, e
	}
	raw, rev, e := NewStore(tx, keys).ReadReady(ctx, n.s)
	if e != nil || rev != n.rev {
		return empty, ErrDenied
	}
	defer clear(raw)
	var pair netatmoPair
	if json.Unmarshal(raw, &pair) != nil || !validNetatmoPair(pair) {
		return empty, ErrInvalid
	}
	var at time.Time
	if e = tx.QueryRowContext(ctx, "SELECT clock_timestamp()").Scan(&at); e != nil {
		return empty, ErrUnavailable
	}
	if !pair.ExpiresAt.After(at.Add(time.Minute)) {
		op, e := NewStore(tx, keys).ClaimOAuth(ctx, n.s, n.rev)
		if e != nil {
			return empty, ErrDenied
		}
		if e = tx.Commit(); e != nil {
			return empty, ErrUnavailable
		}
		if e = finishNetatmoClaim(ctx, g.db, keys, n.s, n.app.ClientID, n.app.ClientSecret, h, tokenEndpoint, clock, pair, n.rev, op); e != nil {
			return empty, e
		}
		return empty, errNewGrantRequired
	}
	if e = tx.Commit(); e != nil {
		return empty, ErrUnavailable
	}
	// Broker calls only the fixed weather endpoint for the exact bound station.
	// Never return OAuth access or refresh tokens to the plugin. Recheck every
	// authorization and revision before delivering readings, not after.
	readings, e := getBoundNetatmoReadings(ctx, h, stationEndpoint, n.station, pair.Access, clock)
	if e != nil {
		return empty, e
	}
	final, e := g.db.BeginTx(ctx, nil)
	if e != nil {
		return empty, ErrUnavailable
	}
	defer final.Rollback()
	latest, e := lockNetatmoPoll(ctx, final, id, device, policy)
	if e != nil || latest.s != n.s || latest.rev != n.rev || latest.station != n.station || latest.owner.UserID != n.owner.UserID || latest.owner.AuthVersion != n.owner.AuthVersion {
		return empty, ErrDenied
	}
	if e = final.Commit(); e != nil {
		return empty, ErrUnavailable
	}
	return readings, nil
}
func getBoundNetatmoReadings(ctx context.Context, h *http.Client, endpoint, station, token string, clock func() time.Time) (netatmoReadings, error) {
	var empty netatmoReadings
	u, e := url.Parse(endpoint)
	if e != nil {
		return empty, ErrUnavailable
	}
	q := u.Query()
	q.Set("device_id", station)
	q.Set("get_favorites", "false")
	u.RawQuery = q.Encode()
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if e != nil {
		return empty, ErrUnavailable
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	res, e := h.Do(req)
	if e != nil {
		return empty, ErrUnavailable
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return empty, ErrUnavailable
	}
	raw, e := io.ReadAll(io.LimitReader(res.Body, 2<<20+1))
	if e != nil || len(raw) > 2<<20 {
		return empty, ErrUnavailable
	}
	defer clear(raw)
	var out struct {
		Status string `json:"status"`
		Body   struct {
			Devices []struct {
				ID        string                     `json:"_id"`
				Type      string                     `json:"type"`
				Reachable *bool                      `json:"reachable"`
				ReadOnly  bool                       `json:"read_only"`
				Favorite  bool                       `json:"favorite"`
				Dashboard map[string]json.RawMessage `json:"dashboard_data"`
			} `json:"devices"`
		} `json:"body"`
	}
	if json.Unmarshal(raw, &out) != nil || out.Status != "ok" {
		return empty, ErrInvalid
	}
	result := netatmoReadings{Values: map[string]float64{}}
	matches := 0
	specs := []struct {
		vendor, key string
		min, max    float64
	}{{"Temperature", "temperature_c", -80, 100}, {"Humidity", "humidity_pct", 0, 100}, {"CO2", "co2_ppm", 0, 100000}, {"Pressure", "pressure_hpa", 0, 2000}, {"Noise", "noise_db", 0, 150}}
	for _, d := range out.Body.Devices {
		if strings.ToLower(d.ID) != station {
			continue
		}
		matches++
		if d.Type != "NAMain" || d.ReadOnly || d.Favorite || d.Reachable == nil || !*d.Reachable {
			return empty, ErrDenied
		}
		var stamp int64
		if json.Unmarshal(d.Dashboard["time_utc"], &stamp) != nil || stamp <= 0 {
			return empty, ErrInvalid
		}
		at := time.Unix(stamp, 0).UTC()
		now := clock()
		if at.Before(now.Add(-30*time.Minute)) || at.After(now.Add(time.Minute)) {
			return empty, ErrInvalid
		}
		result.ObservedAt = at
		for _, spec := range specs {
			v, ok := d.Dashboard[spec.vendor]
			if !ok {
				continue
			}
			var n *float64
			if json.Unmarshal(v, &n) != nil || n == nil || math.IsNaN(*n) || math.IsInf(*n, 0) || *n < spec.min || *n > spec.max {
				return empty, ErrInvalid
			}
			result.Values[spec.key] = *n
		}
	}
	if matches != 1 || len(result.Values) == 0 {
		return empty, ErrDenied
	}
	return result, nil
}
