package plugininstall

// Explicit selected status over authenticated private Unix Agent socket.
// No public endpoint, Engine invocation or legacy Status fallback.
import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"
)

type currentSelectionStatusRequest struct {
	Capability string `json:"capability"`
	CurrentSelectionQuery
}
type currentSelectionStatusResponse struct {
	OK          bool                        `json:"ok"`
	Capability  string                      `json:"capability"`
	Observation CurrentSelectionObservation `json:"observation"`
}

func validCurrentSelectionQuery(q CurrentSelectionQuery) bool {
	return q.Proof.valid() && q.Instance == q.Proof.PluginID && q.Generation > 0 &&
		selectionText(q.HostID, 256) && strings.TrimSpace(q.HostID) == q.HostID &&
		reservationKey.MatchString(q.RequestKey) && reservationKey.MatchString(q.GrantID)
}
func exactCurrentObservationShape(raw []byte) bool {
	doc, ok := reservationShape(raw, "ok", "capability", "observation")
	if !ok {
		return false
	}
	obs, ok := reservationShape(doc["observation"], "host_id", "instance", "request_key", "grant_id", "generation", "proof", "container_id", "preparation_sha256", "identity_sha256")
	if !ok {
		return false
	}
	_, ok = reservationShape(obs["proof"], "catalog_sha256", "entry_sha256", "release_tag", "plugin_id", "version", "image_archive_sha256", "image_archive_size", "image_id", "image_platform", "image_store", "service_identifier")
	return ok
}

// ObserveAuthenticatedCurrentSelection implements the exact opt-in status
// contract of reviewed Agent 778428b. Authentication is the existing
// host-local Unix socket and its freshly loaded bearer, not CE tenant/actor
// authorization. A successful current observation is not a historical
// accepted receipt or independent Docker/health observation.
func (a *UnixAgent) ObserveAuthenticatedCurrentSelection(ctx context.Context, q CurrentSelectionQuery) (string, CurrentSelectionObservation, error) {
	empty := CurrentSelectionObservation{}
	if !validCurrentSelectionQuery(q) {
		return "", empty, ErrAgentSelectionMismatch
	}
	if a == nil || a.http == nil || a.tokenFile == nil {
		return "", empty, ErrAgentOffline
	}
	token, err := a.tokenFile()
	// Empty/missing or malformed token must not trigger an unauthenticated
	// status request. The configured token reader already trims file newline.
	if err != nil || !selectionText(token, 8192) || strings.ContainsAny(token, " \t") || strings.TrimSpace(token) != token {
		return "", empty, ErrAgentOffline
	}
	for _, r := range token {
		if r < 0x21 || r > 0x7e {
			return "", empty, ErrAgentOffline
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	body, err := json.Marshal(currentSelectionStatusRequest{CurrentSelectionObservationCapability, q})
	if err != nil || len(body) > 64*1024 {
		return "", empty, ErrInvalidConfig
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://agent/v1/status", bytes.NewReader(body))
	if err != nil {
		return "", empty, ErrAgentRejected
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res, err := a.http.Do(req)
	if err != nil {
		return "", empty, ErrAgentOffline
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusMethodNotAllowed:
		return "", empty, ErrAgentSelectionUnsupported
	case res.StatusCode == http.StatusConflict:
		return "", empty, ErrAgentConflict
	case res.StatusCode >= 500:
		return "", empty, ErrAgentOffline
	case res.StatusCode != http.StatusOK:
		return "", empty, ErrAgentRejected
	}
	media, _, err := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		return "", empty, ErrAgentSelectionMismatch
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, 64*1024+1))
	if err != nil || ctx.Err() != nil {
		return "", empty, ErrAgentOffline
	}
	if len(raw) > 64*1024 || uniqueSelectionJSON(raw) != nil || !exactCurrentObservationShape(raw) {
		return "", empty, ErrAgentSelectionMismatch
	}
	var out currentSelectionStatusResponse
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&out) != nil || !out.OK || out.Capability != CurrentSelectionObservationCapability ||
		out.Observation.CurrentSelectionQuery != q ||
		!selectionHex.MatchString(out.Observation.ContainerID) || !validPreparationSHA(out.Observation.PreparationSHA256) || !selectionHex.MatchString(out.Observation.IdentitySHA256) {
		return "", empty, ErrAgentSelectionMismatch
	}
	return out.Capability, out.Observation, nil
}

var _ CurrentSelectionObserver = (*UnixAgent)(nil)
