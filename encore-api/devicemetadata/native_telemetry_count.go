package devicemetadata

import (
	"context"
	"encoding/json"
	"encore.app/internal/nativehttp"
	"encore.dev/beta/errs"
	"net/http"
	"os"
	"time"
)

// Match the PostgreSQL planner estimate used by the tenant dashboard.
// Never expose a tenant-wide estimate to a device-scoped principal.
func telemetryEstimate(r *http.Request) (int64, error) {
	identity, err := currentNativeDeviceReadIdentity()
	if err != nil {
		return 0, err
	}
	tenant, err := mustRawTenantID()
	if err != nil || normalizePrincipalID(tenant) != identity.tenantID || len(identity.deviceIDs) > 0 {
		return 0, &errs.Error{Code: errs.PermissionDenied, Message: "tenant scope required"}
	}
	if _, err = parseNativeReadValues(r, nil); err != nil {
		return 0, err
	}
	unavailable := &errs.Error{Code: errs.Unavailable, Message: "telemetry estimate unavailable"}
	if os.Getenv(readingsDSN) == "" || os.Getenv("TP_HISTORY_READINGS_POSTGRES") != "on" {
		return 0, unavailable
	}
	pool, err := readingsPool()
	if err != nil {
		return 0, unavailable
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	var raw []byte
	var plan []struct {
		Plan struct {
			Rows *int64 `json:"Plan Rows"`
		}
	}
	if pool.QueryRow(ctx, "EXPLAIN (FORMAT JSON) SELECT * FROM public.telemetry_datas WHERE tenant_id=$1", tenant).Scan(&raw) != nil || json.Unmarshal(raw, &plan) != nil || len(plan) != 1 || plan[0].Plan.Rows == nil {
		return 0, unavailable
	}
	return *plan[0].Plan.Rows, nil
}

//encore:api auth raw method=GET path=/api/v2/telemetry/message-count
func (s *Service) TelemetryMessageCount(w http.ResponseWriter, r *http.Request) {
	rid := newID()
	count, err := telemetryEstimate(r)
	if err != nil {
		nativehttp.WriteProblem(w, rid, r.URL.Path, err, 0, true)
		return
	}
	nativehttp.WriteJSON(w, rid, r.URL.Path, 200, "", map[string]any{"data": map[string]any{"count": count, "estimated": true}, "meta": RequestMeta{RequestID: rid}})
}
