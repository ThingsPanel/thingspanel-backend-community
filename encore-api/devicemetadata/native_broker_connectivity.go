package devicemetadata

import (
	"bytes"
	"context"
	"encoding/json"
	"encore.app/internal/communityclient"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"time"
)

var errConnectivityUnsupported = errors.New("broker connectivity evidence unsupported")
var errBrokerDeviceMissing = errors.New("broker device unavailable")
var errBrokerConfig = errors.New("broker evidence configuration unavailable")
var errBrokerEvidence = errors.New("broker evidence unavailable")

func nativeBrokerConnectivity(ctx context.Context, identity nativeDeviceReadIdentity, deviceID string) (string, error) {
	switch os.Getenv("TP_MQTT_INPUT_PROFILE") {
	case "legacy":
		return "", errConnectivityUnsupported
	case "ingress_v1":
	default:
		return "", errBrokerConfig
	}
	tenant := identity.rawTenant
	if !communityclient.HasAuthenticatedRead(ctx) || tenant == "" || normalizePrincipalID(tenant) != identity.tenantID {
		return "", errBrokerEvidence
	}
	return requestBrokerEvidence(ctx, tenant, deviceID)
}

// The broker owner verifies the raw tenant against the mapped device. Never
// send the service credential over plaintext off-host or follow redirects.
func requestBrokerEvidence(ctx context.Context, tenant, device string) (string, error) {
	raw, err := brokerEvidenceRequest(ctx, "/v1/runtime/evidence", map[string]string{"tenant": tenant, "device": device}, 4096)
	var e struct {
		Tenant, Device, Status string
		Fresh                  *bool
		AsOf                   time.Time
	}
	if err != nil {
		return "", err
	}
	if json.Unmarshal(raw, &e) != nil || e.Tenant != tenant || e.Device != device || e.Fresh == nil || time.Since(e.AsOf) > 10*time.Second || time.Until(e.AsOf) > 5*time.Second {
		return "", errBrokerEvidence
	}
	switch e.Status {
	case "online", "offline", "unknown":
		if !*e.Fresh {
			return "unknown", nil
		}
		return e.Status, nil
	}
	return "", errBrokerEvidence
}

func brokerEvidenceRequest(ctx context.Context, path string, payload any, limit int64) ([]byte, error) {
	u, err := url.Parse(os.Getenv("TP_BROKER_OWNER_URL"))
	token := os.Getenv("TP_BROKER_EVIDENCE_TOKEN")
	if path == "/v1/runtime/published-evidence" {
		dedicated := os.Getenv("TP_BROKER_PUBLISHED_EVIDENCE_TOKEN")
		if dedicated == token {
			return nil, errBrokerEvidence
		}
		token = dedicated
	}
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") || len(token) < 32 || (u.Scheme != "https" && !(u.Scheme == "http" && net.ParseIP(u.Hostname()).IsLoopback())) {
		return nil, errBrokerConfig
	}
	u.Path = path
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, errBrokerEvidence
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
	if err != nil {
		return nil, errBrokerEvidence
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	client := http.Client{Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return nil, errBrokerEvidence
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound && path == "/v1/runtime/evidence" {
		// The owner returns an empty 404 for a missing tenant-scoped device.
		// A proxy error page is a read failure.
		if body, err := io.ReadAll(io.LimitReader(res.Body, 1)); err == nil && len(body) == 0 {
			return nil, errBrokerDeviceMissing
		}
	}
	if res.StatusCode == 422 && path == "/v1/runtime/published-evidence" {
		return nil, errUnsupportedMetric
	}
	if res.StatusCode != 200 {
		return nil, errBrokerEvidence
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || int64(len(raw)) > limit {
		return nil, errBrokerEvidence
	}
	return raw, nil
}

type brokerSummaryReader struct {
	*communityclient.Client
	tenant string
}

func (r brokerSummaryReader) GetRuntimeSummaries(ctx context.Context, ids []string) ([]communityclient.RuntimeSummary, error) {
	if !communityclient.HasAuthenticatedRead(ctx) || r.tenant == "" || os.Getenv("TP_MQTT_INPUT_PROFILE") != "ingress_v1" || len(ids) == 0 || len(ids) > 200 {
		return nil, errBrokerEvidence
	}
	raw, err := brokerEvidenceRequest(ctx, "/v1/runtime/evidence/batch", map[string]any{"tenant": r.tenant, "deviceIds": ids}, 128<<10)
	var out struct {
		Tenant string
		Items  []communityclient.RuntimeSummary
	}
	if err != nil || json.Unmarshal(raw, &out) != nil || out.Tenant != r.tenant || len(out.Items) != len(ids) {
		return nil, errBrokerEvidence
	}
	// The caller also checks exact device coverage and connectivity values.
	for _, row := range out.Items {
		if row.ObservedAt == nil || time.Since(*row.ObservedAt) > 10*time.Second || time.Until(*row.ObservedAt) > 5*time.Second {
			return nil, errBrokerEvidence
		}
	}
	return out.Items, nil
}
