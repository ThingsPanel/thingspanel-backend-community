package plugininstall

// Optional authenticated reservation protocol, matched to the reviewed Agent
// wire. A receipt is a short-lived ledger assertion, not permission to revoke
// an old workload. No Engine/API or selection-table mutation occurs here.
import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

const SignedEntryReservationCapability = "signed-entry-reservation-v1"
const reservationTTLSeconds int64 = 120

var reservationKey = regexp.MustCompile("^[A-Za-z0-9_-]{1,128}$")

type SelectedReservationRequest struct {
	Capability        string           `json:"capability"`
	HostID            string           `json:"host_id"`
	Instance          string           `json:"instance"`
	ServiceIdentifier string           `json:"service_identifier"`
	OperationID       string           `json:"operation_id"`
	OldGeneration     uint64           `json:"old_generation"`
	TargetGeneration  uint64           `json:"target_generation"`
	RequestKey        string           `json:"request_key"`
	Selection         SignedEntryProof `json:"selection"`
}
type SelectedReservationReceipt struct {
	Request           SelectedReservationRequest `json:"request"`
	OldIdentitySHA256 string                     `json:"old_identity_sha256"`
	CreatedUnix       int64                      `json:"created_unix"`
	ExpiresUnix       int64                      `json:"expires_unix"`
	Cancelled         bool                       `json:"cancelled"`
}

func (r SelectedReservationRequest) valid() bool {
	return r.Capability == SignedEntryReservationCapability && selectionText(r.HostID, 256) && strings.TrimSpace(r.HostID) == r.HostID &&
		r.Selection.valid() && r.Instance == r.Selection.PluginID && r.ServiceIdentifier == r.Selection.ServiceIdentifier &&
		reservationKey.MatchString(r.OperationID) && reservationKey.MatchString(r.RequestKey) && r.OldGeneration > 0 && r.TargetGeneration > r.OldGeneration && r.TargetGeneration-r.OldGeneration == 1
}
func (r SelectedReservationReceipt) valid(request SelectedReservationRequest, now int64, cancelled bool) bool {
	return request.valid() && r.Request == request && selectionHex.MatchString(r.OldIdentitySHA256) &&
		r.CreatedUnix > 0 && r.CreatedUnix <= now && r.ExpiresUnix > now && r.ExpiresUnix > r.CreatedUnix &&
		r.ExpiresUnix-r.CreatedUnix == reservationTTLSeconds && r.Cancelled == cancelled
}

type ExactReservationAgent interface {
	ReservationCapability(context.Context) error
	ReserveSelected(context.Context, SelectedReservationRequest) (SelectedReservationReceipt, error)
	RecheckSelectedReservation(context.Context, SelectedReservationReceipt) (SelectedReservationReceipt, error)
	CancelSelectedReservation(context.Context, SelectedReservationReceipt) (SelectedReservationReceipt, error)
}
type reservationWireResponse struct {
	OK          bool                        `json:"ok"`
	Capability  string                      `json:"capability"`
	Reservation *SelectedReservationReceipt `json:"reservation,omitempty"`
}

// Exact field presence, casing and non-null values. The proof object is
// checked recursively; Go's permissive null and case-alias decoding is not a
// receipt verifier. Duplicate/trailing/depth checks are separate.
func reservationShape(raw []byte, fields ...string) (map[string]json.RawMessage, bool) {
	var q map[string]json.RawMessage
	if json.Unmarshal(raw, &q) != nil || len(q) != len(fields) {
		return nil, false
	}
	for _, k := range fields {
		v, ok := q[k]
		if !ok || bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
			return nil, false
		}
	}
	return q, true
}
func exactReservationShape(raw []byte, capabilityOnly bool) bool {
	if capabilityOnly {
		_, ok := reservationShape(raw, "ok", "capability")
		return ok
	}
	q, ok := reservationShape(raw, "ok", "capability", "reservation")
	if !ok {
		return false
	}
	r, ok := reservationShape(q["reservation"], "request", "old_identity_sha256", "created_unix", "expires_unix", "cancelled")
	if !ok {
		return false
	}
	req, ok := reservationShape(r["request"], "capability", "host_id", "instance", "service_identifier", "operation_id", "old_generation", "target_generation", "request_key", "selection")
	if !ok {
		return false
	}
	_, ok = reservationShape(req["selection"], "catalog_sha256", "entry_sha256", "release_tag", "plugin_id", "version", "image_archive_sha256", "image_archive_size", "image_id", "image_platform", "image_store", "service_identifier")
	return ok
}
func (a *UnixAgent) reservationCall(ctx context.Context, path string, in any) (reservationWireResponse, error) {
	var out reservationWireResponse
	switch path {
	case "/v1/reservation-capability", "/v1/reserve-selected", "/v1/recheck-selected-reservation", "/v1/cancel-selected-reservation":
	default:
		return out, ErrAgentRejected
	}
	token, err := a.tokenFile()
	if err != nil {
		return out, ErrAgentOffline
	}
	body, err := json.Marshal(in)
	if err != nil || len(body) > 64*1024 {
		return out, ErrInvalidConfig
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://agent"+path, bytes.NewReader(body))
	if err != nil {
		return out, ErrAgentRejected
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res, err := a.http.Do(req)
	if err != nil {
		return out, ErrAgentOffline
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode == 404 || res.StatusCode == 405:
		return out, ErrAgentSelectionUnsupported
	case res.StatusCode == 409:
		return out, ErrAgentConflict
	case res.StatusCode >= 500:
		return out, ErrAgentOffline
	case res.StatusCode != 200:
		return out, ErrAgentRejected
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, 65537))
	if err != nil || len(raw) > 65536 || uniqueSelectionJSON(raw) != nil || !exactReservationShape(raw, path == "/v1/reservation-capability") {
		return out, ErrAgentSelectionMismatch
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&out) != nil || !out.OK || out.Capability != SignedEntryReservationCapability {
		return reservationWireResponse{}, ErrAgentSelectionMismatch
	}
	return out, nil
}
func (a *UnixAgent) ReservationCapability(ctx context.Context) error {
	_, err := a.reservationCall(ctx, "/v1/reservation-capability", struct{}{})
	return err
}
func (a *UnixAgent) ReserveSelected(ctx context.Context, r SelectedReservationRequest) (SelectedReservationReceipt, error) {
	return a.reservation(ctx, "/v1/reserve-selected", r, nil, false)
}
func (a *UnixAgent) RecheckSelectedReservation(ctx context.Context, prior SelectedReservationReceipt) (SelectedReservationReceipt, error) {
	return a.reservation(ctx, "/v1/recheck-selected-reservation", prior.Request, &prior, false)
}
func (a *UnixAgent) CancelSelectedReservation(ctx context.Context, prior SelectedReservationReceipt) (SelectedReservationReceipt, error) {
	return a.reservation(ctx, "/v1/cancel-selected-reservation", prior.Request, &prior, true)
}
func (a *UnixAgent) reservation(ctx context.Context, path string, r SelectedReservationRequest, prior *SelectedReservationReceipt, cancel bool) (SelectedReservationReceipt, error) {
	if !r.valid() || prior != nil && !prior.valid(r, time.Now().Unix(), false) {
		return SelectedReservationReceipt{}, ErrAgentSelectionMismatch
	}
	if err := a.ReservationCapability(ctx); err != nil {
		return SelectedReservationReceipt{}, err
	}
	if prior != nil && !prior.valid(r, time.Now().Unix(), false) {
		return SelectedReservationReceipt{}, ErrAgentSelectionMismatch
	}
	out, err := a.reservationCall(ctx, path, r)
	if err != nil {
		return SelectedReservationReceipt{}, err
	}
	if out.Reservation == nil || !out.Reservation.valid(r, time.Now().Unix(), cancel) {
		return SelectedReservationReceipt{}, ErrAgentSelectionMismatch
	}
	if prior != nil {
		expected := *prior
		expected.Cancelled = cancel
		if *out.Reservation != expected {
			return SelectedReservationReceipt{}, ErrAgentSelectionMismatch
		}
	}
	return *out.Reservation, nil
}

// ReservationForPending checks the actual tenant-scoped durable pending head,
// exact revision and old generation before touching the optional Agent. It
// builds the wire only from persisted proof/op/gen. Host ID and future request
// key must come from separately authenticated host identity and operation
// allocation (not tenant input); neither has a durable field in this candidate.
func (r *SelectionRepo) ReservationForPending(ctx context.Context, tenant string, cas SelectionCAS, host, key string) (SelectedReservationRequest, error) {
	if !checkSelectionCAS(cas) {
		return SelectedReservationRequest{}, ErrSelectionConflict
	}
	s, err := r.Read(ctx, tenant, cas.InstallationID)
	if err != nil {
		return SelectedReservationRequest{}, err
	}
	if s.Pending == nil || s.Revision != cas.ExpectedRevision || !matchesSelection(s.Pending, cas) || s.Pending.State != SelectionPending ||
		s.InstallationGeneration != s.Pending.PriorGeneration || s.Pending.PriorGeneration <= 0 || s.Pending.Generation-s.Pending.PriorGeneration != 1 {
		return SelectedReservationRequest{}, ErrSelectionConflict
	}
	p := s.Pending
	req := SelectedReservationRequest{SignedEntryReservationCapability, host, p.Proof.PluginID, p.Proof.ServiceIdentifier, p.OperationID, uint64(p.PriorGeneration), uint64(p.Generation), key, p.Proof}
	if !req.valid() {
		return SelectedReservationRequest{}, ErrSelectionConflict
	}
	return req, nil
}

// CheckPendingReservation does not hold a DB transaction across an RPC. Re-read
// after the response and fail closed on a concurrent change. A successful
// result is still not a cross-process fence and never mutates the DB or engine.
// An ambiguous/lost reply must be reconciled with the identical operation/key;
// never allocate a replacement operation or silently fall back.
func (r *SelectionRepo) CheckPendingReservation(ctx context.Context, a Agent, tenant string, cas SelectionCAS, host, key string, prior *SelectedReservationReceipt, cancel bool) (SelectedReservationReceipt, error) {
	req, err := r.ReservationForPending(ctx, tenant, cas, host, key)
	if err != nil {
		return SelectedReservationReceipt{}, err
	}
	if cancel && prior == nil || prior != nil && !prior.valid(req, time.Now().Unix(), false) {
		return SelectedReservationReceipt{}, ErrAgentSelectionMismatch
	}
	ar, ok := a.(ExactReservationAgent)
	if !ok {
		return SelectedReservationReceipt{}, ErrAgentSelectionUnsupported
	}
	var result SelectedReservationReceipt
	switch {
	case cancel:
		result, err = ar.CancelSelectedReservation(ctx, *prior)
	case prior != nil:
		result, err = ar.RecheckSelectedReservation(ctx, *prior)
	default:
		result, err = ar.ReserveSelected(ctx, req)
	}
	if err != nil {
		return SelectedReservationReceipt{}, err
	}
	if !result.valid(req, time.Now().Unix(), cancel) {
		return SelectedReservationReceipt{}, ErrAgentSelectionMismatch
	}
	if prior != nil {
		expected := *prior
		expected.Cancelled = cancel
		if result != expected {
			return SelectedReservationReceipt{}, ErrAgentSelectionMismatch
		}
	}
	again, err := r.ReservationForPending(ctx, tenant, cas, host, key)
	if err != nil {
		return SelectedReservationReceipt{}, err
	}
	if again != req || !result.valid(req, time.Now().Unix(), cancel) {
		return SelectedReservationReceipt{}, ErrSelectionConflict
	}
	return result, nil
}

var _ ExactReservationAgent = (*UnixAgent)(nil)
