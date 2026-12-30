package plugininstall

// Strict optional read-only historical intent metadata. No caller/runtime
// wiring, selected execution, old legacy Uninstall binding or completion.
import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"
)

const PrepareIntentReadbackCapability = "prepare-operation-intent-readback-v1"

type PrepareIntentReadbackRequest struct {
	Reservation            SelectedReservationRequest `json:"reservation"`
	Phase                  string                     `json:"phase"`
	PreparationSHA256      string                     `json:"preparation_sha256"`
	IdentityRecordID       string                     `json:"identity_record_id"`
	AuthorityContextSHA256 string                     `json:"authority_context_sha256"`
}
type PrepareIntentReadbackReceipt struct {
	Request           PrepareIntentReadbackRequest `json:"request"`
	State             string                       `json:"state"`
	OldIdentitySHA256 string                       `json:"old_identity_sha256"`
	ContainerName     string                       `json:"container_name"`
	ReceiptSHA256     string                       `json:"receipt_sha256"`
}

// All fields must come from separately authenticated, durably retained
// operation context. Neither current pending proof nor this readback can
// manufacture the absent identity, authority or prior receipt digest.
type ExpectedPrepareIntentReadback struct {
	Request           PrepareIntentReadbackRequest
	OldIdentitySHA256 string
	ReceiptSHA256     string
}
type prepareIntentReadbackWire struct {
	Capability    string                       `json:"capability"`
	Request       PrepareIntentReadbackRequest `json:"request"`
	ReceiptSHA256 string                       `json:"receipt_sha256"`
}
type prepareIntentReadbackResponse struct {
	OK         bool                         `json:"ok"`
	Capability string                       `json:"capability"`
	Intent     PrepareIntentReadbackReceipt `json:"intent"`
}

func (q PrepareIntentReadbackRequest) valid() bool {
	return q.Reservation.valid() && q.Phase == "prepare" && validPreparationSHA(q.PreparationSHA256) && reservationKey.MatchString(q.IdentityRecordID) && selectionHex.MatchString(q.AuthorityContextSHA256)
}
func prepareIntentSHA(value any) (string, error) {
	b, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:]), nil
}
func prepareIntentName(q SelectedReservationRequest) string {
	h, err := prepareIntentSHA([]string{q.HostID, q.Instance, q.RequestKey})
	if err != nil {
		return ""
	}
	return "tp-agent-prepared-" + h[:40]
}
func (r PrepareIntentReadbackReceipt) digest() string {
	r.ReceiptSHA256 = ""
	h, err := prepareIntentSHA(r)
	if err != nil {
		return ""
	}
	return h
}
func (e ExpectedPrepareIntentReadback) expected() (PrepareIntentReadbackReceipt, bool) {
	if !e.Request.valid() || !selectionHex.MatchString(e.OldIdentitySHA256) || !selectionHex.MatchString(e.ReceiptSHA256) {
		return PrepareIntentReadbackReceipt{}, false
	}
	r := PrepareIntentReadbackReceipt{e.Request, "intent-only", e.OldIdentitySHA256, prepareIntentName(e.Request.Reservation), e.ReceiptSHA256}
	// Exact same typed Go field order as Agent 7284397; trusted expected hash
	// remains mandatory and cannot be obtained from the read response.
	return r, r.ContainerName != "" && r.digest() == e.ReceiptSHA256
}
func exactPrepareIntentReadbackShape(raw []byte) bool {
	doc, ok := reservationShape(raw, "ok", "capability", "intent")
	if !ok {
		return false
	}
	i, ok := reservationShape(doc["intent"], "request", "state", "old_identity_sha256", "container_name", "receipt_sha256")
	if !ok {
		return false
	}
	req, ok := reservationShape(i["request"], "reservation", "phase", "preparation_sha256", "identity_record_id", "authority_context_sha256")
	if !ok {
		return false
	}
	r, ok := reservationShape(req["reservation"], "capability", "host_id", "instance", "service_identifier", "operation_id", "old_generation", "target_generation", "request_key", "selection")
	if !ok {
		return false
	}
	_, ok = reservationShape(r["selection"], "catalog_sha256", "entry_sha256", "release_tag", "plugin_id", "version", "image_archive_sha256", "image_archive_size", "image_id", "image_platform", "image_store", "service_identifier")
	return ok
}

// ReadPrepareIntent returns historical intent-only metadata, even if old
// ledger generation/reservation was superseded. Never authorization, effect
// success, current container state or accepted historical selection.
func (a *UnixAgent) ReadPrepareIntent(ctx context.Context, e ExpectedPrepareIntentReadback) (PrepareIntentReadbackReceipt, error) {
	empty := PrepareIntentReadbackReceipt{}
	want, ok := e.expected()
	if !ok {
		return empty, ErrAgentSelectionMismatch
	}
	if a == nil || a.http == nil || a.tokenFile == nil {
		return empty, ErrAgentOffline
	}
	token, err := a.tokenFile()
	if err != nil || !selectionText(token, 8192) || strings.ContainsAny(token, " \t") || strings.TrimSpace(token) != token {
		return empty, ErrAgentOffline
	}
	for _, r := range token {
		if r < 0x21 || r > 0x7e {
			return empty, ErrAgentOffline
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	body, err := json.Marshal(prepareIntentReadbackWire{PrepareIntentReadbackCapability, e.Request, e.ReceiptSHA256})
	if err != nil || len(body) > 64*1024 {
		return empty, ErrInvalidConfig
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://agent/v1/status", bytes.NewReader(body))
	if err != nil {
		return empty, ErrAgentRejected
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res, err := a.http.Do(req)
	if err != nil {
		return empty, ErrAgentOffline
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusMethodNotAllowed:
		return empty, ErrAgentSelectionUnsupported
	case res.StatusCode == http.StatusConflict:
		return empty, ErrAgentConflict
	case res.StatusCode >= 500:
		return empty, ErrAgentOffline
	case res.StatusCode != http.StatusOK:
		return empty, ErrAgentRejected
	}
	media, _, err := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		return empty, ErrAgentSelectionMismatch
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, 65537))
	if err != nil || ctx.Err() != nil {
		return empty, ErrAgentOffline
	}
	if len(raw) > 65536 || uniqueSelectionJSON(raw) != nil || !exactPrepareIntentReadbackShape(raw) {
		return empty, ErrAgentSelectionMismatch
	}
	var out prepareIntentReadbackResponse
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&out) != nil || !out.OK || out.Capability != PrepareIntentReadbackCapability || out.Intent != want || out.Intent.digest() != e.ReceiptSHA256 {
		return empty, ErrAgentSelectionMismatch
	}
	return out.Intent, nil
}
