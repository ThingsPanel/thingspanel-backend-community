package platformconfig

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

//encore:api auth raw sensitive method=GET path=/api/v2/configurable-devices
func (s *Service) ListConfigurableDevices(w http.ResponseWriter, r *http.Request) {
	d, ok := s.pageIdentity(w, r, "api/v1/device/tenant/list")
	if !ok {
		return
	}
	if d.TenantID == "" || d.Delegated || len(d.AuthorizedDeviceIDs) > 0 || len(d.Roles) != 1 || (d.Roles[0] != "TENANT_ADMIN" && d.Roles[0] != "TENANT_USER") {
		http.Error(w, "forbidden", 403)
		return
	}
	if _, ok = s.pageIdentity(w, r, "api/v2/configurable-devices"); !ok {
		return
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	limits := map[string]int{"page": 6, "pageSize": 3, "search": 99, "groupId": 36, "scope": 7}
	for k, v := range q {
		if limits[k] == 0 || len(v) != 1 || !validConfigText(v[0], limits[k]) {
			http.Error(w, "invalid filter", 400)
			return
		}
	}
	group, scope := q.Get("groupId"), q.Get("scope")
	page, size := 1, 20
	if q.Has("page") {
		page, _ = strconv.Atoi(q.Get("page"))
	}
	if q.Has("pageSize") {
		size, _ = strconv.Atoi(q.Get("pageSize"))
	}
	if err != nil || page < 1 || size < 1 || size > 200 || (scope != "" && scope != "bound" && scope != "unbound") {
		http.Error(w, "invalid query", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	items, err := s.login.ConfigurableDevices(ctx, d.TenantID, group, q.Get("search"), scope, page, size)
	configResult(w, items, 200, err)
}
