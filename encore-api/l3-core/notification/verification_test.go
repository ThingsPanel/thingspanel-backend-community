package notification

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"encore.app/l3-core/notification/contract"
	"github.com/google/uuid"
)

func TestVerificationEmailBoundary(t *testing.T) {
	const deployment = "test-install"
	token := strings.Repeat("a", 48)
	origin := "https://smtp-adapter.example.org"
	claimed := map[string]bool{}
	sends := 0
	outcome := "accepted"
	h := verificationHandler{token: token, deployment: deployment, origin: origin, ready: func() error { return nil },
		config: json.RawMessage(`{"host":"mail.example.org","from_password":"private","port":465,"from_email":"system@example.org","ssl":true}`),
		claim: func(_ context.Context, got, id string, expiry time.Time) (PluginRuntime, error) {
			if got != origin || time.Until(expiry) <= 0 {
				t.Fatal("invalid claim")
			}
			if claimed[id] {
				return PluginRuntime{}, errVerificationReplay
			}
			claimed[id] = true
			return PluginRuntime{Origin: origin}, nil
		},
		send: func(_ context.Context, rt PluginRuntime, req contract.PluginSendRequestV1) contract.PluginSendResultV1 {
			sends++
			raw, err := json.Marshal(req)
			var wire contract.PluginSendRequestV1
			if err != nil || DecodeNotificationBody(raw, "PluginSendRequest", &wire) != nil {
				t.Fatal("invalid SMTP adapter request")
			}
			if rt.Origin != origin || wire.TenantID != "platform" || wire.InstanceID != "platform-verification-smtp" || wire.Channel != "email" ||
				wire.Recipient.Address != "person@example.org" || wire.Content.Text == nil || *wire.Content.Text != "Your verification code is 012345" ||
				wire.Content.Title == nil || !strings.Contains(string(wire.Config), "private") || !claimed[wire.DeliveryID] {
				t.Fatal("unexpected verification email")
			}
			return contract.PluginSendResultV1{DeliveryID: wire.DeliveryID, Outcome: outcome}
		},
	}
	expiry := time.Now().UTC().Add(4 * time.Minute).Format(time.RFC3339Nano)
	payload := map[string]string{"requestId": uuid.NewString(), "email": "person@example.org", "purpose": "register", "code": "012345", "expiresAt": expiry}
	call := func(tk, dep string, want int) {
		t.Helper()
		raw, _ := json.Marshal(payload)
		r := httptest.NewRequest(http.MethodPost, "/internal/notification/verification-email", strings.NewReader(string(raw)))
		r.Header.Set("Authorization", "Bearer "+tk)
		r.Header.Set("X-Notification-Deployment", dep)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if rec.Code != want || rec.Body.Len() != 0 {
			t.Fatalf("expected empty %d, got %d", want, rec.Code)
		}
	}
	call("wrong", deployment, 403)
	call(token, "another", 403)
	cfg := h.config
	h.config = nil
	call(token, deployment, 503)
	h.config = cfg
	for _, invalid := range [][2]string{{"purpose", "other"}, {"code", "1234a6"}, {"code", "12345"}, {"email", "invalid"},
		{"expiresAt", time.Now().Add(-time.Minute).Format(time.RFC3339)}, {"expiresAt", time.Now().Add(time.Hour).Format(time.RFC3339)},
		{"tenantId", "a"}, {"title", "custom"}, {"requestId", "invalid"}} {
		k := invalid[0]
		prev, ok := payload[k]
		payload[k] = invalid[1]
		call(token, deployment, 400)
		if ok {
			payload[k] = prev
		} else {
			delete(payload, k)
		}
	}
	if sends != 0 || len(claimed) != 0 {
		t.Fatal("rejected message reached sender")
	}
	call(token, deployment, 204)
	call(token, deployment, 409)
	payload["purpose"] = "reset_password"
	payload["requestId"] = uuid.NewString()
	outcome = "unknown"
	call(token, deployment, 502)
	call(token, deployment, 409)
	if sends != 2 {
		t.Fatalf("unexpected SMTP attempts: %d", sends)
	}
}

func TestVerificationReservationPostgres(t *testing.T) {
	store, db := newMigratedTestStore(t)
	ctx := context.Background()
	origin := "https://smtp.example.test"
	manifest := contract.PluginManifestV1{APIVersion: "1.0", PluginID: defaultSMTPPluginID, Name: "SMTP", PluginVersion: "1.0.1",
		Channels: []contract.Channel{contract.ChannelEmail}, ContentModes: []string{"text"}, ConfigSchema: json.RawMessage(`{"type":"object"}`), RecipientSchema: json.RawMessage(`{"type":"object"}`)}
	_, err := store.RegisterPlugin(ctx, "tenant", "verification-smtp-register", strings.Repeat("a", 64), contract.PluginRegistration{
		PluginID: manifest.PluginID, PluginVersion: manifest.PluginVersion, Origin: origin, AuthSecret: "fixture-auth", ManifestDigest: strings.Repeat("b", 64)}, manifest)
	if err != nil {
		t.Fatal(err)
	}
	id := uuid.NewString()
	expires := time.Now().UTC().Add(4 * time.Minute)
	if _, err = store.claimVerification(ctx, "https://wrong.example.test", id, expires); err == nil {
		t.Fatal("wrong origin accepted")
	}
	attempts := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() { _, err := store.claimVerification(ctx, origin, id, expires); attempts <- err }()
	}
	a, b := <-attempts, <-attempts
	if !(a == nil && errors.Is(b, errVerificationReplay) || b == nil && errors.Is(a, errVerificationReplay)) {
		t.Fatal("expected one reservation and one conflict", a, b)
	}
	var isolated bool
	err = db.QueryRow(`SELECT (SELECT count(*)=1 FROM notification_verification_attempts)
 AND NOT EXISTS(SELECT FROM notification_requests) AND NOT EXISTS(SELECT FROM notification_deliveries)`).Scan(&isolated)
	if err != nil || !isolated {
		t.Fatal("code cannot be queued or appear in notification history", err)
	}
}
