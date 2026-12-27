package devicemetadata

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"encore.app/internal/authz"
	"encore.app/l1-access/authn"
	"encore.dev"
)

//encore:api auth raw sensitive method=GET,PUT path=/api/v2/devices/:deviceID/control-bindings
func (s *Service) DeviceControlBindings(w http.ResponseWriter, r *http.Request) {
	forwardDeviceControl(w, r, "bindings", encore.CurrentRequest().PathParams.Get("deviceID"))
}

//encore:api auth raw sensitive method=POST path=/api/v2/devices/:deviceID/control-executions
func (s *Service) ExecuteDeviceControl(w http.ResponseWriter, r *http.Request) {
	forwardDeviceControl(w, r, "executions", encore.CurrentRequest().PathParams.Get("deviceID"))
}

func forwardDeviceControl(w http.ResponseWriter, r *http.Request, action, rawID string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	fail := func(status int) { w.WriteHeader(status); _ = json.NewEncoder(w).Encode(map[string]int{"code": status}) }
	identity, err := currentNativeDeviceControlIdentity()
	if err != nil || (r.Method == http.MethodPut && !authz.Can(authn.CurrentData(), "device", "write")) {
		fail(403)
		return
	}
	id, err := nativeReadUUID(rawID)
	if err != nil || r.URL.RawQuery != "" {
		fail(400)
		return
	}
	if !identity.permits(id) {
		fail(404)
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 32768))
	if err != nil || r.Method == http.MethodGet && len(raw) != 0 || r.Method == http.MethodPost && len(r.Header.Values("Idempotency-Key")) != 1 {
		fail(400)
		return
	}
	endpoint := strings.TrimRight(os.Getenv("TP_RUNTIME_OWNER_URL"), "/")
	parsed, err := url.Parse(endpoint)
	token, deployment := os.Getenv("TP_AUTOMATION_SERVICE_TOKEN"), os.Getenv("TP_SOURCE_DEPLOYMENT_ID")
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || len(token) < 32 || deployment == "" {
		fail(503)
		return
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, endpoint+"/internal/automation/controls/"+id+"/"+action, bytes.NewReader(raw))
	if err != nil {
		fail(503)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Automation-Tenant", identity.rawTenant)
	req.Header.Set("X-Automation-Deployment", deployment)
	req.Header.Set("X-Control-Actor", identity.subjectID)
	if r.Method == http.MethodPost {
		req.Header.Set("Idempotency-Key", r.Header.Get("Idempotency-Key"))
	}
	client := http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		fail(503)
		return
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case 400, 403, 404, 409:
		fail(resp.StatusCode)
		return
	case 200, 202:
	default:
		fail(503)
		return
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 65537))
	var receipt struct {
		Code int             `json:"code"`
		Data json.RawMessage `json:"data"`
	}
	if err != nil || len(body) > 65536 || json.Unmarshal(body, &receipt) != nil || receipt.Code != 200 || len(receipt.Data) == 0 || (resp.StatusCode == 202) != (r.Method == http.MethodPost) {
		fail(503)
		return
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(body)
}
