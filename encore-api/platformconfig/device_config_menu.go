package platformconfig

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

//encore:api auth raw sensitive method=GET path=/api/v1/device_config/menu
func (s *Service) DeviceConfigMenu(w http.ResponseWriter, r *http.Request) {
	d, ok := s.pageIdentity(w, r, "api/v1/device_config/menu")
	if !ok {
		return
	}
	if strings.TrimSpace(d.TenantID) == "" || (d.Roles[0] != "TENANT_ADMIN" && d.Roles[0] != "TENANT_USER") {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	kind := q.Get("device_type")
	if err != nil || (kind != "" && kind != "1" && kind != "2" && kind != "3") {
		http.Error(w, "invalid device type", http.StatusBadRequest)
		return
	}
	for field, limit := range map[string]int{"device_type": 1, "device_config_name": 99, "protocol_type": 50} {
		value := q.Get(field)
		if len(q[field]) > 1 || !utf8.ValidString(value) || utf8.RuneCountInString(value) > limit || strings.ContainsRune(value, 0) {
			http.Error(w, "invalid device configuration filter", http.StatusBadRequest)
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	options, err := s.login.DeviceConfigMenu(ctx, d.TenantID, q.Get("device_config_name"), kind, q.Get("protocol_type"))
	if err != nil {
		http.Error(w, "read unavailable", http.StatusServiceUnavailable)
		return
	}
	writePlatformJSON(w, http.StatusOK, map[string]any{"code": 200, "message": "success", "data": options})
}
