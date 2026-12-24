package platformconfig

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strconv"
	"time"
)

//encore:api auth raw sensitive method=GET path=/api/v1/ui_elements
func (s *Service) MenuDirectory(w http.ResponseWriter, r *http.Request) {
	d, ok := s.pageIdentity(w, r, "api/v1/ui_elements")
	if !ok {
		return
	}
	if d.Roles[0] != "SYS_ADMIN" {
		http.Error(w, "forbidden", 403)
		return
	}
	q := r.URL.Query()
	page, e1 := strconv.ParseInt(q.Get("page"), 10, 32)
	size, e2 := strconv.ParseInt(q.Get("page_size"), 10, 32)
	if e1 != nil || e2 != nil || page < 1 || size < 1 || size > 1000 {
		http.Error(w, "invalid pagination", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	nodes, err := loadMenu(ctx, s.database, d.UserID, "", d.Roles, true)
	if err != nil {
		http.Error(w, "menu unavailable", 503)
		return
	}
	total := int64(len(nodes))
	start := min(total, (page-1)*size)
	writePlatformJSON(w, 200, map[string]any{"code": 200, "message": "success", "data": map[string]any{"total": total, "list": nodes[start:min(start+size, total)]}})
}

//encore:api auth raw sensitive method=GET path=/api/v1/user/tenant/statistics
func (s *Service) TenantStatistics(w http.ResponseWriter, r *http.Request) {
	d, ok := s.pageIdentity(w, r, "api/v1/user/tenant/statistics")
	if !ok {
		return
	}
	if !directStatisticsAdmin(d.Roles, d.Delegated) {
		http.Error(w, "forbidden", 403)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	var data json.RawMessage
	err := s.database.QueryRowContext(ctx, tenantStatisticsQuery()).Scan(&data)
	writeRead(w, data, err)
}

func directStatisticsAdmin(roles []string, delegated bool) bool {
	return !delegated && len(roles) == 1 && roles[0] == "SYS_ADMIN"
}

func tenantStatisticsQuery() string {
	if os.Getenv("TP_TENANT_STATISTICS_VIEW") == "1" {
		return "SELECT payload FROM public.tp_tenant_statistics_v1"
	}
	return `WITH tenants AS (
 SELECT created_at::date AS joined,last_visit_time::date AS visited FROM users WHERE authority='TENANT_ADMIN'),
 daily AS (SELECT joined,count(*) AS n FROM tenants WHERE joined>=current_date-29 GROUP BY joined),
 trend AS (SELECT to_char(current_date-i,'YYYY-MM-DD') AS date,COALESCE(n,0) AS new_total,
 (SELECT count(*) FROM tenants WHERE joined<current_date-29)+sum(COALESCE(n,0)) OVER(ORDER BY i DESC) AS cumulative_total
 FROM generate_series(29,0,-1) i LEFT JOIN daily ON joined=current_date-i)
 SELECT json_build_object('summary',json_build_object('total',count(*),
 'active_today',count(*) FILTER(WHERE visited=current_date),
 'active_last_7_days',count(*) FILTER(WHERE visited BETWEEN current_date-6 AND current_date),
 'active_last_30_days',count(*) FILTER(WHERE visited BETWEEN current_date-29 AND current_date),
 'inactive_over_30_days',count(*) FILTER(WHERE visited IS NULL OR visited<current_date-29)),
 'revisit',json_build_object('revisited',count(visited),'not_revisited',count(*)-count(visited)),
 'trend',(SELECT json_agg(trend ORDER BY date) FROM trend)) FROM tenants`
}
