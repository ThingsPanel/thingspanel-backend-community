package platformconfig

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"time"
)

//encore:api auth raw sensitive method=GET path=/api/v1/service/plugin/select
func (s *Service) PluginOptions(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.pageIdentity(w, r, "api/v1/service/plugin/select"); !ok {
		return
	}
	raw := r.URL.Query().Get("device_type")
	if raw == "3" {
		raw = "2"
	}
	if raw != "" && raw != "1" && raw != "2" {
		http.Error(w, "invalid device type", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	var data json.RawMessage
	err := s.database.QueryRowContext(ctx, `SELECT json_build_object(
 'protocol',jsonb_build_array(jsonb_build_object('name','MQTT','service_identifier','MQTT')) ||
 COALESCE(jsonb_agg(jsonb_build_object('name',name,'service_identifier',service_identifier) ORDER BY name)
 FILTER(WHERE service_type=1 AND ($1='' OR device_type=$1)),'[]'::jsonb),
 'service',COALESCE(jsonb_agg(jsonb_build_object('name',name,'service_identifier',service_identifier,'service_plugin_id',id) ORDER BY name)
 FILTER(WHERE service_type=2),'[]'::jsonb)) FROM public.tp_plugin_choices_v1`, raw).Scan(&data)
	writeRead(w, data, err)
}

func writeRead(w http.ResponseWriter, data json.RawMessage, err error) {
	if err != nil {
		http.Error(w, "read unavailable", 503)
		return
	}
	writePlatformJSON(w, 200, map[string]any{"code": 200, "message": "success", "data": data})
}

//encore:api auth raw sensitive method=GET path=/api/v1/datapolicy
func (s *Service) RetentionSettings(w http.ResponseWriter, r *http.Request) {
	d, ok := s.pageIdentity(w, r, "api/v1/datapolicy")
	if !ok {
		return
	}
	if d.Roles[0] != "SYS_ADMIN" {
		http.Error(w, "forbidden", 403)
		return
	}
	s.readPage(w, r, `WITH filtered AS (SELECT id,data_type,retention_days,last_cleanup_time,last_cleanup_data_time,enabled,remark FROM data_policy)`, "id")
}

// Only constant projections and orders from the handlers above enter the SQL.
// The count and page share a snapshot, even when the requested page is empty.
func (s *Service) readPage(w http.ResponseWriter, r *http.Request, projection, order string, filters ...any) {
	q := r.URL.Query()
	page, e1 := strconv.ParseInt(q.Get("page"), 10, 32)
	size, e2 := strconv.ParseInt(q.Get("page_size"), 10, 32)
	if e1 != nil || e2 != nil || page < 1 || size < 1 || size > 1000 {
		http.Error(w, "invalid pagination", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	var data json.RawMessage
	args := append([]any{size, (page - 1) * size}, filters...)
	err := s.database.QueryRowContext(ctx, projection+` SELECT json_build_object('total',(SELECT count(*) FROM filtered),
 'list',COALESCE((SELECT json_agg(t) FROM (SELECT * FROM filtered ORDER BY `+order+` LIMIT $1 OFFSET $2)t),'[]'::json))`, args...).Scan(&data)
	writeRead(w, data, err)
}
