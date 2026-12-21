package automation

import (
	"encoding/json"
	"encore.app/automation/ports"
	"encore.app/automation/runtime"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestNodeRedNotification(t *testing.T) {
	token := strings.Repeat("n", 32)
	t.Setenv("TP_AUTOMATION_SERVICE_TOKEN", token)
	t.Setenv("TP_SOURCE_DEPLOYMENT_ID", "deployment")
	now := time.Now().UTC().Add(-time.Second)
	n := nodeRedNotification{GroupID: "policy1", EventID: "msg1", Subject: "温度", Text: "36°C", OccurredAt: now}
	raw, _ := json.Marshal(n)
	body := string(raw)
	ready := ports.NotificationResult{HTTPStatus: 202, ResponseCode: 200, State: ports.NotificationAccepted, IntakeStatus: "ready", NotificationID: "n1", DeliveryIDs: []string{"d1"}}
	notifier := &scriptedNotifier{results: []ports.NotificationResult{ready}}
	service := &Service{rt: runtime.New(nil, nil, notifier, nil, nil)}
	submit := func(tenant, payload string, status int) string {
		t.Helper()
		req := httptest.NewRequest("POST", "/internal/automation/node-red-notification", strings.NewReader(payload))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Automation-Deployment", "deployment")
		req.Header.Set("X-Automation-Tenant", tenant)
		w := httptest.NewRecorder()
		service.NodeRedNotification(w, req)
		if w.Code != status {
			t.Fatalf("got %d, want %d", w.Code, status)
		}
		return w.Body.String()
	}
	submit("", body, 403)
	for _, bad := range []string{body + "{}", strings.Replace(body, "{", `{"tenantId":"other",`, 1), strings.Replace(body, "policy1", " ", 1), strings.Replace(body, "msg1", strings.Repeat("x", 129), 1), strings.Replace(body, now.Format(time.RFC3339Nano), now.Add(-24*time.Hour).Format(time.RFC3339Nano), 1), strings.Replace(body, now.Format(time.RFC3339Nano), now.Add(time.Hour).Format(time.RFC3339Nano), 1)} {
		submit("tenant", bad, 400)
	}
	if notifier.count() != 0 {
		t.Fatal("invalid request submitted")
	}
	var response map[string]string
	if json.Unmarshal([]byte(submit("tenant", body, 200)), &response) != nil || !reflect.DeepEqual(response, map[string]string{"eventId": "msg1", "status": "accepted", "notificationId": "n1"}) {
		t.Fatalf("unexpected response %v", response)
	}
	submit("tenant", body, 200)
	got := notifier.at(0)
	if !reflect.DeepEqual(got, notifier.at(1)) || got.TenantID != "tenant" || got.PolicyID != "policy1" || got.IdempotencyKey != "node-red-50d40159a2959e036368a8a61408beef-c3af6971f4ea6da29235ae593e503f24" || !got.OccurredAt.Equal(now) || !got.ExpiresAt.Equal(now.Add(24*time.Hour)) || !reflect.DeepEqual(got.Variables, map[string]any{"sourceType": "automation", "nodeRedEventId": "msg1"}) {
		t.Fatal("changed owner intent")
	}
	service.rt = runtime.New(nil, nil, nil, nil, nil)
	submit("tenant", body, 503)
	service.rt = runtime.New(nil, nil, ports.NewHTTPNotificationOwner(ports.Config{}), nil, nil)
	submit("tenant", body, 503)
	for _, tc := range []struct {
		status int
		change func(*ports.NotificationResult)
	}{
		{409, func(r *ports.NotificationResult) { r.HTTPStatus = 409 }},
		{403, func(r *ports.NotificationResult) { r.HTTPStatus = 403 }},
		{503, func(r *ports.NotificationResult) { r.HTTPStatus = 401 }},
		{422, func(r *ports.NotificationResult) { r.IntakeStatus = "blocked" }},
		{422, func(r *ports.NotificationResult) { r.IntakeStatus = "rejected" }},
		{502, func(r *ports.NotificationResult) { r.IntakeStatus = "" }},
		{502, func(r *ports.NotificationResult) { r.State = ports.NotificationAcceptanceUnknown }},
		{502, func(r *ports.NotificationResult) { r.ResponseCode = 500 }},
		{502, func(r *ports.NotificationResult) { r.NotificationID = " " }},
		{502, func(r *ports.NotificationResult) { r.DeliveryIDs = nil }},
		{502, func(r *ports.NotificationResult) { r.DeliveryIDs = []string{"d", ""} }},
	} {
		result := ready
		tc.change(&result)
		service.rt = runtime.New(nil, nil, &scriptedNotifier{results: []ports.NotificationResult{result}}, nil, nil)
		submit("tenant", body, tc.status)
	}
}
