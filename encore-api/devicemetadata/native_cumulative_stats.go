package devicemetadata

import (
	"net/http"
	"slices"
	"strconv"

	"encore.app/internal/nativehttp"
	"encore.app/l1-access/authn"
	"encore.dev"
	"encore.dev/beta/errs"
)

// These lifetime counts have no time window or deduplication guarantee.
// Keep them separate from NativeDeviceDiagnostic.Stats.
func cumulativeMetric(values map[string]string, totalField, failedField string) NativeDiagnosticCounter {
	total, err := strconv.ParseInt(values[totalField], 10, 64)
	if err != nil || total < 0 || total > 9007199254740991 {
		return incompleteCounter()
	}
	var failed int64
	if raw, ok := values[failedField]; ok {
		failed, err = strconv.ParseInt(raw, 10, 64)
		if err != nil || failed < 0 {
			return incompleteCounter()
		}
	}
	// The collector counts storage failures by point but totals by message.
	success := max(int64(0), total-failed)
	result := NativeDiagnosticCounter{Success: &success, Total: &total, Complete: true}
	if total > 0 {
		rate := float64(success) / float64(total)
		result.SuccessRate = &rate
	}
	return result
}

//encore:api auth raw method=GET path=/api/v2/devices/:deviceID/cumulative-statistics
func (s *Service) GetDeviceCumulativeStatistics(w http.ResponseWriter, r *http.Request) {
	requestID := newID()
	fail := func(err error) { nativehttp.WriteProblem(w, requestID, r.URL.Path, err, 0, true) }
	identity, err := currentNativeDeviceReadIdentity()
	if err != nil {
		fail(err)
		return
	}
	actor := authn.CurrentData()
	if actor == nil || actor.Delegated || (!slices.Contains(actor.Roles, "TENANT_ADMIN") && !slices.Contains(actor.Roles, "SYS_ADMIN")) {
		fail(&errs.Error{Code: errs.PermissionDenied, Message: "device statistics require an administrator"})
		return
	}
	if _, err = parseNativeReadValues(r, nil); err != nil {
		fail(err)
		return
	}
	id, err := nativeReadUUID(encore.CurrentRequest().PathParams.Get("deviceID"))
	if err != nil {
		fail(err)
		return
	}
	external, err := loadRuntimeDeviceID(r.Context(), identity, id)
	if err != nil {
		fail(err)
		return
	}
	store, err := ownedDebugStore(r.Context(), identity.tenantID, external)
	if err != nil {
		fail(err)
		return
	}
	values, err := store.HGetAll(r.Context(), "device:"+external+":diagnostics:stats").Result()
	if err != nil {
		fail(runtimeUpstreamError(err))
		return
	}
	stats := NativeDiagnosticStats{
		Uplink:   cumulativeMetric(values, "uplink_total", "uplink_failed"),
		Downlink: cumulativeMetric(values, "downlink_total", "downlink_failed"),
		Storage:  cumulativeMetric(values, "uplink_total", "storage_failed"),
	}
	w.Header().Set("Cache-Control", "no-store")
	nativehttp.WriteJSON(w, requestID, r.URL.Path, http.StatusOK, "", map[string]any{"data": map[string]any{"deviceId": id, "stats": stats}, "meta": RequestMeta{RequestID: requestID}})
}
