package platformconfig

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

//encore:api auth raw sensitive method=GET path=/api/v1/service/plugin/info
func (s *Service) ServicePluginInfo(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.pageIdentity(w, r, "api/v1/service/plugin/info"); !ok {
		return
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	id := q.Get("service_identifier")
	if err != nil || len(q["service_identifier"]) != 1 || strings.TrimSpace(id) == "" || !utf8.ValidString(id) || utf8.RuneCountInString(id) > 100 || strings.IndexFunc(id, unicode.IsControl) >= 0 {
		http.Error(w, "invalid service_identifier", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	info, err := s.login.ServicePluginByIdentifier(ctx, id)
	if err != nil {
		http.Error(w, "read unavailable", 503)
		return
	}
	if info == nil {
		writePlatformJSON(w, 200, map[string]any{"code": 101001, "message": "service unavailable"})
		return
	}
	writePlatformJSON(w, 200, map[string]any{"code": 200, "message": "success", "data": info})
}
