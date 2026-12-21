package ports

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

func TestAutomationNotificationMatchesActualCoreWireSchema(t *testing.T) {
	raw, err := os.ReadFile("../../l3-core/notification/wire_schema/source-event-v1.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	document, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	compiler := jsonschema.NewCompiler()
	compiler.AssertFormat()
	if err := compiler.AddResource("https://notification.test/source.json", document); err != nil {
		t.Fatal(err)
	}
	schema, err := compiler.Compile("https://notification.test/source.json")
	if err != nil {
		t.Fatal(err)
	}
	occurred := time.Date(2026, 12, 21, 5, 0, 1, 987654321, time.UTC)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveLeaseFixture(t, w, r, "deployment-a") {
			return
		}
		var body any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if err := schema.Validate(body); err != nil {
			t.Errorf("automation produced an invalid Core request: %v", err)
			w.WriteHeader(400)
			return
		}
		data := body.(map[string]any)
		if _, ok := data["groupRevision"]; ok || data["occurredAt"] != occurred.Format(time.RFC3339Nano) {
			t.Error("policy pinned or event time truncated")
		}
		if data["useDefault"] != true && data["notificationGroupId"] != "group-a" {
			t.Error("policy selection lost")
		}
		if r.Header.Get("Idempotency-Key") != "notification-key" && r.Header.Get("Idempotency-Key") != "notification-default" {
			t.Error("idempotency key lost")
		}
		w.WriteHeader(202)
		_, _ = w.Write([]byte(`{"code":0,"data":{"accepted":true,"notificationId":"notice-1","deliveryIds":["delivery-1"],"intakeStatus":"ready"}}`))
	}))
	defer server.Close()
	owner := NewHTTPNotificationOwner(Config{NotificationURL: server.URL, NotificationServiceIdentity: fixtureIdentity, DeploymentID: "deployment-a"})
	result, err := owner.Submit(context.Background(), NotificationRequest{TenantID: "tenant-a", PolicyID: "group-a", Subject: "acceptance", Text: "body", Variables: map[string]any{"sourceType": "automation"}, SourceEventID: "event-a", ActionID: "action-a", IdempotencyKey: "notification-key", OccurredAt: occurred, ExpiresAt: occurred.Add(time.Hour)})
	if err != nil || result.State != NotificationAccepted {
		t.Fatalf("valid notification not accepted: %+v %v", result, err)
	}
	result, err = owner.Submit(context.Background(), NotificationRequest{TenantID: "tenant-a", UseDefault: true, Subject: "alarm", Text: "body", SourceEventID: "event-b", ActionID: "action-b", IdempotencyKey: "notification-default", OccurredAt: occurred, ExpiresAt: occurred.Add(time.Hour)})
	if err != nil || result.State != NotificationAccepted {
		t.Fatalf("default event rejected: %+v %v", result, err)
	}
}
