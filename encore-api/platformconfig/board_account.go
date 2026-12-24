package platformconfig

import (
	"net/http"
)

//encore:api auth raw sensitive method=GET path=/api/v1/user/tenant/id
func (s *Service) CurrentTenant(w http.ResponseWriter, r *http.Request) {
	d, ok := s.pageIdentity(w, r, "api/v1/user/tenant/id")
	if !ok {
		return
	}
	writePlatformJSON(w, 200, map[string]any{"code": 200, "message": "success", "data": d.TenantID})
}

//encore:api auth raw sensitive method=GET path=/api/v1/board/device/total
func (s *Service) BoardDeviceTotal(w http.ResponseWriter, r *http.Request) {
	d, ok := s.pageIdentity(w, r, "api/v1/board/device/total")
	if !ok {
		return
	}
	s.boardRead(w, r, `SELECT to_json(count(*)) FROM devices WHERE $1::boolean OR tenant_id=$2`, d.Roles[0] == "SYS_ADMIN", d.TenantID)
}
