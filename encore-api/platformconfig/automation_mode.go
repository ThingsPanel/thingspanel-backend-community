package platformconfig

import (
	"net/http"
	"os"
	"strings"
)

// Only the deployment that provisions the native uplink and scheduler together
// routes this request here. Never infer legacy mode from a missing setting.
//
//encore:api auth raw sensitive method=GET path=/api/v1/automation/runtime
func (s *Service) AutomationMode(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.pageIdentity(w, r, "api/v1/automation/runtime"); !ok {
		return
	}
	if os.Getenv("TP_AUTOMATION_MODE") != "native" || len(strings.TrimSpace(os.Getenv("TP_AUTOMATION_SERVICE_TOKEN"))) < 32 || strings.TrimSpace(os.Getenv("TP_SOURCE_DEPLOYMENT_ID")) == "" {
		writePlatformJSON(w, 503, map[string]any{"code": 503, "message": "automation configuration invalid"})
		return
	}
	writePlatformJSON(w, 200, map[string]any{"code": 200, "message": "success", "data": map[string]string{"mode": "native"}})
}
