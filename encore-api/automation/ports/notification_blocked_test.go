package ports

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestNotificationBlockedIsNotHandedOff(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveLeaseFixture(t, w, r, "deployment-a") {
			return
		}
		if r.Header.Get("Idempotency-Key") != "run:0:notify" || r.Header.Get("Authorization") != "Bearer fixture-scoped-credential-00000000-tenant-a-source" {
			t.Error("lost tenant or step identity")
		}
		w.WriteHeader(http.StatusAccepted)
		fmt.Fprint(w, `{"code":200,"data":{"accepted":true,"notificationId":"blocked-1","deliveryIds":[],"intakeStatus":"blocked","blockedReason":"group_revision_unavailable"}}`)
	}))
	defer srv.Close()
	owner := NewHTTPNotificationOwner(Config{NotificationURL: srv.URL, DeploymentID: "deployment-a", NotificationServiceIdentity: fixtureIdentity})
	got, err := owner.Submit(context.Background(), NotificationRequest{TenantID: "tenant-a", PolicyID: "policy", GroupRevision: 9999, SourceEventID: "event", ActionID: "run:0:notify", IdempotencyKey: "run:0:notify", Variables: map[string]any{"sourceType": "automation"}})
	if err != nil || got.State != NotificationFailed || got.Message != "group_revision_unavailable" || got.NotificationID != "blocked-1" || len(got.DeliveryIDs) != 0 {
		t.Fatalf("blocked outcome: %+v %v", got, err)
	}
}

func TestNotificationReceiptMetadata(t *testing.T) {
	for _, tc := range []struct {
		status, code int
		intake, body string
	}{
		{202, 200, "ready", `{"code":200,"data":{"accepted":true,"notificationId":"n1","deliveryIds":["d1"],"intakeStatus":"ready"}}`},
		{409, 0, "", "conflict"},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if serveLeaseFixture(t, w, r, "deployment-a") {
				return
			}
			w.WriteHeader(tc.status)
			fmt.Fprint(w, tc.body)
		}))
		owner := NewHTTPNotificationOwner(Config{NotificationURL: srv.URL, DeploymentID: "deployment-a", NotificationServiceIdentity: fixtureIdentity})
		got, err := owner.Submit(context.Background(), NotificationRequest{TenantID: "tenant-a", PolicyID: "policy", SourceEventID: "event", ActionID: "notify", IdempotencyKey: "key"})
		srv.Close()
		if err != nil || got.HTTPStatus != tc.status || got.ResponseCode != tc.code || got.IntakeStatus != tc.intake {
			t.Fatalf("lost receipt metadata: %+v %v", got, err)
		}
	}
}
