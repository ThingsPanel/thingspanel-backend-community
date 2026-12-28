package authcore

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestVerificationEmailOnlyUsesPrivateEndpoint(t *testing.T) {
	token := strings.Repeat("v", 48)
	t.Setenv("NOTIFICATION_VERIFICATION_TOKEN", token)
	t.Setenv("NOTIFICATION_ENCORE_CA_FILE", "")
	t.Setenv("NOTIFICATION_SOURCE_DEPLOYMENT_ID", "install-a")
	expires := time.Now().UTC().Add(5 * time.Minute)
	for _, test := range []struct {
		purpose string
		status  int
	}{
		{"register", 204}, {"reset_password", 204}, {"register", 307}, {"reset_password", 502},
	} {
		attempts := 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			attempts++
			if r.Method != http.MethodPost || r.URL.Path != "/internal/notification/verification-email" || r.URL.RawQuery != "" ||
				r.Header.Get("Authorization") != "Bearer "+token || r.Header.Get("X-Notification-Deployment") != "install-a" {
				t.Error("unexpected verification request")
			}
			var req map[string]string
			if json.NewDecoder(r.Body).Decode(&req) != nil || len(req) != 5 || req["purpose"] != test.purpose ||
				req["email"] != "recipient@example.org" || req["code"] != "012345" || req["expiresAt"] != expires.Format(time.RFC3339Nano) || uuid.Validate(req["requestId"]) != nil {
				t.Error("invalid verification payload")
			}
			w.Header().Set("Location", "/forbidden")
			w.WriteHeader(test.status)
		}))
		t.Setenv("NOTIFICATION_ENCORE_BASE_URL", server.URL)
		send, err := newVerificationSender()
		if err != nil {
			t.Fatal(err)
		}
		err = send(context.Background(), "recipient@example.org", "012345", test.purpose == "register", expires)
		server.Close()
		if (err == nil) != (test.status == 204) || attempts != 1 {
			t.Fatalf("unexpected result for %d, attempts=%d", test.status, attempts)
		}
	}
}

func TestVerificationEmailRequiresDedicatedIdentity(t *testing.T) {
	t.Setenv("NOTIFICATION_ENCORE_BASE_URL", "http://127.0.0.1:18091")
	t.Setenv("NOTIFICATION_SOURCE_DEPLOYMENT_ID", "install-a")
	t.Setenv("NOTIFICATION_SERVICE_TOKEN", strings.Repeat("s", 48))
	t.Setenv("NOTIFICATION_MEMBER_READER_TOKEN", strings.Repeat("r", 48))
	for _, token := range []string{"", strings.Repeat("s", 48), strings.Repeat("r", 48)} {
		t.Setenv("NOTIFICATION_VERIFICATION_TOKEN", token)
		if _, err := newVerificationSender(); err == nil {
			t.Error("shared or missing identity accepted")
		}
	}
	t.Setenv("NOTIFICATION_VERIFICATION_TOKEN", strings.Repeat("v", 48))
	t.Setenv("NOTIFICATION_ENCORE_BASE_URL", "http://nonlocal.example.org")
	if _, err := newVerificationSender(); err == nil {
		t.Error("insecure external origin accepted")
	}
}
