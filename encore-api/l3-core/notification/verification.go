package notification

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"encore.app/l3-core/notification/contract"
	"github.com/google/uuid"
)

type verificationRequest struct {
	RequestID string `json:"requestId"`
	Email     string `json:"email" encore:"sensitive"`
	Code      string `json:"code" encore:"sensitive"`
	Purpose   string `json:"purpose"`
	ExpiresAt string `json:"expiresAt"`
}

type verificationHandler struct {
	token, deployment, origin string
	config                    json.RawMessage
	loadMailbox               func(context.Context, json.RawMessage) (json.RawMessage, int64, error)
	ready                     func() error
	claim                     func(context.Context, string, string, time.Time) (PluginRuntime, error)
	send                      func(context.Context, PluginRuntime, contract.PluginSendRequestV1) contract.PluginSendResultV1
}

var errVerificationReplay = errors.New("verification already attempted")

// This synchronous path accepts no template, tenant, channel or provider override.
// Never enqueue the code, record it in delivery history, or retry an uncertain send.
func (h *verificationHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if h.ready == nil || h.ready() != nil || !validateManagedServiceConfig(h.token, h.deployment) ||
		!strings.HasPrefix(h.origin, "https://") || !validPluginOriginShape(h.origin) {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	if len(r.Header.Values("Authorization")) != 1 || len(r.Header.Values("X-Notification-Deployment")) != 1 ||
		subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+h.token)) != 1 ||
		r.Header.Get("X-Notification-Deployment") != h.deployment {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	var req verificationRequest
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
	if err != nil || contract.DecodeStrictJSON(raw, &req) != nil || !req.valid() {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	expiry, err := time.Parse(time.RFC3339Nano, req.ExpiresAt)
	now := time.Now()
	if err != nil || !expiry.After(now) || expiry.After(now.Add(5*time.Minute)) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	config := h.config
	var version int64
	if h.loadMailbox != nil {
		config, version, err = h.loadMailbox(ctx, config)
	}
	if err != nil || len(config) > 16384 || !json.Valid(config) || config[0] != '{' {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	runtime, err := h.claim(ctx, h.origin, req.RequestID, expiry)
	if errors.Is(err, errVerificationReplay) {
		w.WriteHeader(http.StatusConflict)
		return
	}
	if err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	title := "ThingsPanel password reset"
	if req.Purpose == "register" {
		title = "ThingsPanel registration"
	}
	body := "Your verification code is " + req.Code
	result := h.send(ctx, runtime, contract.PluginSendRequestV1{
		APIVersion: "1.0", DeliveryID: req.RequestID, AttemptID: uuid.NewString(),
		TenantID: "platform", InstanceID: "platform-verification-smtp", ConfigVersion: max(version, 1),
		Channel: contract.ChannelEmail, Recipient: contract.Recipient{Kind: "email", Address: req.Email},
		Content: contract.PluginContentV1{Kind: "text", Title: &title, Text: &body},
		Config:  config, ExpiresAt: req.ExpiresAt,
	})
	if result.Outcome != "accepted" || result.DeliveryID != req.RequestID || result.ReceiptExpected || result.Error != nil {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (r verificationRequest) valid() bool {
	id, err := uuid.Parse(r.RequestID)
	if err != nil || id == uuid.Nil || id.String() != r.RequestID || !validCatalogAddress("email", r.Email) ||
		(r.Purpose != "register" && r.Purpose != "reset_password") || len(r.Code) != 6 {
		return false
	}
	for _, c := range r.Code {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// Reserve an attempt before contacting the adapter. Concurrent requests cannot
// both send, even if the first call times out after SMTP accepted the message.
func (s *Store) claimVerification(ctx context.Context, origin, id string, expiry time.Time) (PluginRuntime, error) {
	db, err := s.database()
	if err != nil {
		return PluginRuntime{}, err
	}
	runtime, err := s.verificationRuntime(ctx, origin)
	if err != nil {
		return PluginRuntime{}, err
	}
	res, err := db.ExecContext(ctx, `WITH expired AS (
		DELETE FROM notification_verification_attempts WHERE expires_at < NOW() - INTERVAL '5 minutes'
	) INSERT INTO notification_verification_attempts(request_id,expires_at)
	SELECT $1,$2 WHERE $2::timestamptz > NOW() ON CONFLICT DO NOTHING`, id, expiry)
	if err != nil {
		return PluginRuntime{}, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return PluginRuntime{}, err
	}
	if n == 0 {
		return PluginRuntime{}, errVerificationReplay
	}
	return runtime, nil
}

func (s *Store) verificationRuntime(ctx context.Context, origin string) (PluginRuntime, error) {
	db, err := s.database()
	if err != nil {
		return PluginRuntime{}, err
	}
	return s.readRegistrationRuntime(ctx, db.QueryRowContext(ctx, `SELECT id,registration_version,origin,auth_key_ref,auth_ciphertext,auth_aad_version
		FROM notification_plugin_registrations WHERE plugin_id=$1 AND origin=$2 AND plugin_version='1.0.1'
		AND enabled AND archived_at IS NULL`, defaultSMTPPluginID, origin))
}
