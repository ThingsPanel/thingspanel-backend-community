package platformconfig

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"time"
	"unicode/utf8"
)

// These counters use the persisted Community projection. They do not assert
// live broker evidence, which is exposed separately by device runtime-state.
const boardDeviceSQL = `SELECT json_build_object('device_total', total, 'device_on', online, 'device_offline', total-online)
 FROM (SELECT count(*) AS total, count(*) FILTER (WHERE activate_flag='active' AND is_online=1) AS online
 FROM devices WHERE ($2::boolean OR tenant_id=$1) AND (NOT $3::boolean OR activate_flag<>'inactive')) counts`

func (s *Service) boardRead(w http.ResponseWriter, r *http.Request, query string, args ...any) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	var data json.RawMessage
	err := s.database.QueryRowContext(ctx, query, args...).Scan(&data)
	writeRead(w, data, err)
}

//encore:api auth raw sensitive method=GET path=/api/v1/board/device
func (s *Service) BoardDevice(w http.ResponseWriter, r *http.Request) {
	d, ok := s.pageIdentity(w, r, "api/v1/board/device")
	if !ok {
		return
	}
	platform := d.Roles[0] == "SYS_ADMIN"
	// The historical tenant dashboard includes inactive devices in this total.
	s.boardRead(w, r, boardDeviceSQL, d.TenantID, platform, platform)
}

const boardTenantSQL = `WITH tenants AS (SELECT created_at FROM users WHERE authority='TENANT_ADMIN'),` + boardTenantSummary
const boardTenantSummary = `
 monthly AS (SELECT extract(month FROM created_at)::int AS mon,count(*) AS num FROM tenants
 WHERE created_at>$3 GROUP BY 1)
 SELECT json_build_object('user_total',count(*),
 'user_added_yesterday',count(*) FILTER (WHERE created_at >= $1),
 'user_added_month',count(*) FILTER (WHERE created_at >= $2),
 'user_list_month',(SELECT json_agg(monthly ORDER BY mon) FROM monthly)) FROM tenants`

// The tenant page counts the first tenant administrator only. It does not
// expose the platform-wide registration totals or another tenant's users.
//
//encore:api auth raw sensitive method=GET path=/api/v1/board/tenant/user/info
func (s *Service) BoardTenantAccount(w http.ResponseWriter, r *http.Request) {
	d, ok := s.pageIdentity(w, r, "api/v1/board/tenant/user/info")
	if !ok {
		return
	}
	if d.TenantID == "" {
		http.Error(w, "tenant required", 403)
		return
	}
	s.tenantTotals(w, r, `WITH tenants AS (SELECT created_at FROM users WHERE authority='TENANT_ADMIN' AND tenant_id=$4 ORDER BY id LIMIT 1),`+boardTenantSummary, d.TenantID)
}

func (s *Service) tenantTotals(w http.ResponseWriter, r *http.Request, query string, scope ...any) {
	now := time.Now()
	start := func(m time.Month, day int) time.Time {
		return time.Date(now.Year(), m, day, 0, 0, 0, 0, now.Location())
	}
	// Preserve the original GetYesterdayBegin boundary (midnight minus one
	// nanosecond), including its historical interpretation of this field.
	dates := []any{start(now.Month(), now.Day()).Add(-time.Nanosecond).UTC(), start(now.Month(), 1).UTC(), start(time.January, 1)}
	s.boardRead(w, r, query, append(dates, scope...)...)
}

// Count the last pre-window state once in the first bucket. LAG turns
// repeated reports into zero deltas, including at the exact start boundary.
const boardTrendSQL = `WITH initial AS (
 SELECT DISTINCT ON (device_id) device_id,status,change_time,id FROM device_status_history h
 WHERE h.tenant_id=$1 AND EXISTS (SELECT 1 FROM devices d WHERE d.tenant_id=$1 AND d.id=h.device_id AND d.created_at<=$3)
 AND change_time<=$2 ORDER BY device_id,change_time DESC,id DESC
), events AS (
 SELECT * FROM initial UNION ALL
 SELECT device_id,status,change_time,id FROM device_status_history h
 WHERE h.tenant_id=$1 AND EXISTS (SELECT 1 FROM devices d WHERE d.tenant_id=$1 AND d.id=h.device_id AND d.created_at<=$3)
 AND change_time>$2 AND change_time<=$3
), changes AS (
 SELECT date_trunc('hour',greatest(change_time,$2::timestamptz)) AS bucket,
 (status=1)::int-lag((status=1)::int,1,0) OVER(PARTITION BY device_id ORDER BY change_time,id) AS delta FROM events
), hourly AS (SELECT bucket,sum(delta) AS delta FROM changes GROUP BY bucket),
 totals AS (SELECT count(*) AS total FROM devices WHERE tenant_id=$1 AND created_at<=$3),
 series AS (
 SELECT bucket, sum(coalesce(delta,0)) OVER(ORDER BY bucket) AS online
 FROM generate_series(date_trunc('hour',$2::timestamptz),date_trunc('hour',$3::timestamptz),interval '1 hour') AS hours(bucket)
 LEFT JOIN hourly USING(bucket))
 SELECT json_build_object('points',json_agg(json_build_object(
 'timestamp',bucket,'device_total',total,'device_online',online,'device_offline',total-online) ORDER BY bucket))
 FROM series CROSS JOIN totals`

func boardRange(q url.Values, now time.Time) (time.Time, time.Time, bool) {
	bounds := [2]int64{now.Unix() - 48*3600, now.Unix()}
	for i, k := range []string{"start_time", "end_time"} {
		if raw, ok := q[k]; ok {
			if len(raw) != 1 {
				return time.Time{}, time.Time{}, false
			}
			n, err := strconv.ParseInt(raw[0], 10, 64)
			if err != nil || n < -62135596800 || n > 253402300799 {
				return time.Time{}, time.Time{}, false
			}
			bounds[i] = n
		}
	}
	return time.Unix(bounds[0], 0).UTC(), time.Unix(bounds[1], 0).UTC(), bounds[0] <= bounds[1] && bounds[1]-bounds[0] <= 30*86400
}

//encore:api auth raw sensitive method=GET path=/api/v1/board/trend
func (s *Service) BoardTrend(w http.ResponseWriter, r *http.Request) {
	d, ok := s.pageIdentity(w, r, "api/v1/board/trend")
	if !ok {
		return
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	tenant := q.Get("tenant_id")
	start, end, valid := boardRange(q, time.Now())
	if err != nil || len(q["tenant_id"]) > 1 || utf8.RuneCountInString(tenant) > 36 || !valid {
		http.Error(w, "invalid trend query", 400)
		return
	}
	if tenant == "" {
		tenant = d.TenantID
	}
	if tenant != d.TenantID && d.Roles[0] != "SYS_ADMIN" {
		http.Error(w, "forbidden", 403)
		return
	}
	s.boardRead(w, r, boardTrendSQL, tenant, start, end)
}
