package platformconfig

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

//encore:api auth raw sensitive method=GET path=/api/v1/user/selector
func (s *Service) UserSelector(w http.ResponseWriter, r *http.Request) {
	d, ok := s.pageIdentity(w, r, "api/v1/user/selector")
	if !ok {
		return
	}
	if strings.TrimSpace(d.TenantID) == "" || (d.Roles[0] != "TENANT_ADMIN" && d.Roles[0] != "TENANT_USER") {
		http.Error(w, "forbidden", 403)
		return
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	page, e1 := strconv.ParseInt(q.Get("page"), 10, 32)
	size, e2 := strconv.ParseInt(q.Get("page_size"), 10, 32)
	name := q.Get("name")
	if err != nil || e1 != nil || e2 != nil || page < 1 || size < 1 || size > 1000 || len(q["page"]) != 1 || len(q["page_size"]) != 1 || len(q["name"]) > 1 || !utf8.ValidString(name) || utf8.RuneCountInString(name) > 50 || strings.ContainsRune(name, 0) {
		http.Error(w, "invalid selector query", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	data, err := s.login.UserSelector(ctx, d.TenantID, name, int(page), int(size))
	if err != nil {
		http.Error(w, "read unavailable", 503)
		return
	}
	writePlatformJSON(w, 200, map[string]any{"code": 200, "message": "success", "data": data})
}
