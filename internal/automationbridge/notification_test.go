package automationbridge

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestNodeRedNotificationBridge(t *testing.T) {
	for _, tc := range []struct {
		code int
		body string
		want int
	}{
		{200, `{"status":"accepted","eventId":"evt","notificationId":"id"}`, 200},
		{200, `{"status":"accepted","eventId":"other","notificationId":"id"}`, 502},
		{200, `{"status":"accepted","eventId":"evt"}`, 502},
		{403, "", 403}, {409, "", 409}, {422, "", 422}, {503, "", 503}, {500, "", 502},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "POST" || r.URL.Path != "/internal/automation/node-red-notification" || r.Header.Get(TenantHeader) != "tenant" || r.Header.Get(DeploymentHeader) != "deployment" || r.Header.Get("Authorization") != "Bearer bridge" {
				t.Error("incorrect owner request")
			}
			var in map[string]string
			if json.NewDecoder(r.Body).Decode(&in) != nil || len(in) != 5 || in["occurredAt"] != "1970-01-01T00:00:00Z" || in["eventId"] != "evt" {
				t.Error("incorrect payload")
			}
			w.WriteHeader(tc.code)
			_, _ = w.Write([]byte(tc.body))
		}))
		c := Client{url: srv.URL, token: "bridge", deployment: "deployment", http: bridgeHTTP}
		id, status := c.Notify(context.Background(), "tenant", NodeRedNotification{EventID: "evt", GroupID: "group", Subject: "subject", Text: "message"}, time.Unix(0, 0).UTC())
		srv.Close()
		if status != tc.want || (id == "id") != (status == 200) {
			t.Errorf("%+v got %d %q", tc, status, id)
		}
	}
}
