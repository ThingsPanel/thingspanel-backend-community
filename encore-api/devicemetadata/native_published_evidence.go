package devicemetadata

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"encore.app/l1-access/authn"
	"encore.app/thingmodel"
	"encore.dev"
	"encore.dev/beta/errs"
)

var errUnsupportedMetric = errors.New("published telemetry metric unavailable")

type evidenceWindow struct {
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
	Keys  []string  `json:"keys"`
	Limit int       `json:"limit"`
}

func parseEvidenceWindow(raw string) (*evidenceWindow, error) {
	q, e := url.ParseQuery(raw)
	bad := invalidGroupQuery("provide one start, end and keys, up to eight keys and 200 points in 24 hours")
	if e != nil || len(q["start"]) != 1 || len(q["end"]) != 1 || len(q["keys"]) != 1 || len(q["limit"]) > 1 || len(q) > 3+len(q["limit"]) {
		return nil, bad
	}
	w := &evidenceWindow{Limit: 100, Keys: strings.Split(q.Get("keys"), ",")}
	w.Start, e = time.Parse(time.RFC3339, q.Get("start"))
	if e != nil {
		return nil, bad
	}
	w.End, e = time.Parse(time.RFC3339, q.Get("end"))
	if e != nil || w.Start.IsZero() || !w.Start.Before(w.End) || w.End.Sub(w.Start) > 24*time.Hour || len(w.Keys) > 8 {
		return nil, bad
	}
	if q.Has("limit") {
		w.Limit, e = strconv.Atoi(q.Get("limit"))
		if e != nil || w.Limit < 1 || w.Limit > 200 {
			return nil, bad
		}
	}
	seen := map[string]bool{}
	for _, key := range w.Keys {
		if key == "" || len(key) > 255 || key != strings.TrimSpace(key) || seen[key] {
			return nil, bad
		}
		seen[key] = true
	}
	return w, nil
}

//encore:api auth raw sensitive method=GET path=/api/v2/devices/:deviceID/published-evidence
func (s *Service) PublishedDeviceEvidence(w http.ResponseWriter, r *http.Request) {
	s.deviceEvidence(w, r, false)
}

//encore:api auth raw sensitive method=GET path=/api/v2/devices/:deviceID/telemetry-evidence
func (s *Service) PublishedTelemetryEvidence(w http.ResponseWriter, r *http.Request) {
	s.deviceEvidence(w, r, true)
}

func (s *Service) deviceEvidence(w http.ResponseWriter, r *http.Request, history bool) {
	w.Header().Set("Cache-Control", "no-store")
	requestID := newID()
	fail := func(err error) { writeGroupReadProblem(w, requestID, r.URL.Path, err) }
	who, err := currentNativeDeviceReadIdentity()
	if err != nil {
		fail(err)
		return
	}
	user := authn.CurrentData()
	if user == nil || user.Delegated || (!slices.Contains(user.Roles, "TENANT_ADMIN") && !slices.Contains(user.Roles, "TENANT_USER") && !slices.Contains(user.Roles, "SYS_ADMIN")) {
		fail(&errs.Error{Code: errs.PermissionDenied, Message: "user session required"})
		return
	}
	id, err := nativeReadUUID(encore.CurrentRequest().PathParams.Get("deviceID"))
	if err != nil {
		fail(err)
		return
	}
	if !who.permits(id) {
		fail(&errs.Error{Code: errs.NotFound, Message: "device not found"})
		return
	}
	var window *evidenceWindow
	if history {
		window, err = parseEvidenceWindow(r.URL.RawQuery)
	} else if r.URL.RawQuery != "" {
		err = invalidGroupQuery("unexpected query")
	}
	if err != nil {
		fail(err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
	defer cancel()
	data, err := readPublishedEvidence(ctx, who, id, window)
	if err != nil {
		fail(err)
		return
	}
	writeGroupReadJSON(w, requestID, r.URL.Path, 200, "", map[string]any{"data": data, "meta": RequestMeta{RequestID: requestID}})
}

type publishedOwnerResponse struct {
	Tenant, Device, Snapshot string
	State                    struct {
		DeviceID    string    `json:"device_id"`
		Status      string    `json:"status"`
		Fresh       bool      `json:"fresh"`
		Source      string    `json:"source"`
		Connections int64     `json:"connections"`
		AsOf        time.Time `json:"as_of"`
	} `json:"state"`
	Items     []json.RawMessage `json:"items"`
	Truncated *bool             `json:"truncated"`
}

func readPublishedEvidence(ctx context.Context, who nativeDeviceReadIdentity, id string, window *evidenceWindow) (map[string]any, error) {
	tx, err := beginTenantGroupTx(ctx, who.tenantID, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, runtimeUpstreamError(err)
	}
	defer tx.Rollback()
	d, err := getNativeDeviceRecordTx(ctx, tx, who.tenantID, id)
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, runtimeUpstreamError(err)
	}
	if d.ActivationState != "active" || d.AdministrativeState != "enabled" {
		return nil, &errs.Error{Code: errs.NotFound, Message: "active device not found"}
	}
	binding := d.ModelBinding
	if binding == nil || d.TemplateID == nil || os.Getenv("TP_MQTT_INPUT_PROFILE") != "ingress_v1" {
		return nil, &errs.Error{Code: errs.FailedPrecondition, Message: "published model and ingress_v1 required"}
	}
	runtimeID, err := resolveRuntimeDeviceID(d.RuntimeRef, id)
	if err != nil {
		return nil, err
	}
	publication, err := thingmodel.Version(ctx, binding.ModelID, binding.PublishedRevision)
	if err != nil {
		return nil, err
	}
	if publication == nil || publication.ModelID != binding.ModelID || publication.PublishedRevision != binding.PublishedRevision || publication.SnapshotID != binding.SnapshotID || publication.Checksum != binding.SnapshotDigest || publication.Resources.ModelID != binding.ModelID {
		return nil, runtimeUpstreamError(errBrokerEvidence)
	}
	payload := map[string]any{"tenant": who.rawTenant, "device": runtimeID, "snapshot": binding.SnapshotID}
	if window != nil {
		payload["window"] = window
		payload["model"] = publication.Model
	}
	raw, err := brokerEvidenceRequest(ctx, "/v1/runtime/published-evidence", payload, 20<<20)
	if errors.Is(err, errUnsupportedMetric) {
		return nil, invalidGroupQuery("requested telemetry field is not readable and observable")
	}
	var result publishedOwnerResponse
	if err != nil || json.Unmarshal(raw, &result) != nil || result.Tenant != who.rawTenant || result.Device != runtimeID || result.Snapshot != binding.SnapshotID || result.State.DeviceID != runtimeID || result.State.Source != "ingress_v1" || time.Since(result.State.AsOf) > 10*time.Second || time.Until(result.State.AsOf) > 5*time.Second {
		return nil, runtimeUpstreamError(errBrokerEvidence)
	}
	if result.State.Status != "online" && result.State.Status != "offline" && result.State.Status != "unknown" {
		return nil, runtimeUpstreamError(errBrokerEvidence)
	}
	if !result.State.Fresh {
		result.State.Status = "unknown"
	}
	out := map[string]any{"deviceId": id, "templateId": *d.TemplateID, "binding": binding, "state": result.State, "resourceRevision": publication.Resources.Revision}
	if window == nil {
		out["model"] = publication.Model
		out["resources"] = publication.Resources
	} else {
		if result.Truncated == nil || result.Items == nil || len(result.Items) > window.Limit {
			return nil, runtimeUpstreamError(errBrokerEvidence)
		}
		out["window"] = window
		out["items"] = result.Items
		out["truncated"] = *result.Truncated
		out["windowBasis"] = "observed_at"
	}
	return out, nil
}
