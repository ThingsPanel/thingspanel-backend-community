package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"project/pkg/global"
)

func TestNodeRedSourceLeaseAndPolicy(t *testing.T) {
	db := miniredis.RunT(t)
	old := global.REDIS
	client := redis.NewClient(&redis.Options{Addr: db.Addr()})
	global.REDIS = client
	t.Cleanup(func() { global.REDIS = old; _ = client.Close() })
	identity, token := strings.Repeat("a", 36), strings.Repeat("b", 36)
	var firstBody, firstKey string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			t.Error("unexpected method")
		}
		raw, _ := io.ReadAll(r.Body)
		switch r.URL.Path {
		case "/internal/notification/source-credentials":
			if r.Header.Get("Authorization") != "Bearer "+identity || r.Header.Get("X-Notification-Deployment") != "test-deploy" {
				t.Error("wrong identity")
			}
			var req map[string]string
			if json.Unmarshal(raw, &req) != nil || req["purpose"] != "source" {
				t.Error("bad lease request")
			}
			tenant := req["tenantId"]
			if tenant == "denied" {
				tenant = "other"
			}
			fmt.Fprintf(w, `{"code":200,"data":{"deploymentId":"test-deploy","purpose":"source","tenantId":%q,"credential":%q,"expiresAt":%q}}`, tenant, token, time.Now().UTC().Add(15*time.Minute).Format(time.RFC3339))
		case "/api/v2/notification-ingress/events":
			if r.Header.Get("Authorization") != "Bearer "+token {
				t.Error("wrong bearer")
			}
			var req struct {
				TenantID, NotificationGroupID string
				Payload                       struct {
					Text      string
					Variables map[string]string
				}
			}
			if json.Unmarshal(raw, &req) != nil || req.TenantID != "demo" || req.NotificationGroupID != "policy" || req.Payload.Variables["sourceType"] != "automation" {
				t.Error("wrong scope or event type")
			}
			key := r.Header.Get("Idempotency-Key")
			if key == "" {
				t.Error("missing event key")
			}
			if req.Payload.Text == "blocked" {
				w.WriteHeader(202)
				fmt.Fprint(w, `{"code":200,"data":{"accepted":true,"intakeStatus":"blocked","notificationId":"n1","deliveryIds":[]}}`)
				return
			}
			if firstBody == "" {
				firstBody, firstKey = string(raw), key
			}
			if firstKey != key {
				t.Error("key changed on replay")
			}
			if firstBody != string(raw) {
				w.WriteHeader(409)
				return
			}
			w.WriteHeader(202)
			fmt.Fprint(w, `{"code":200,"data":{"accepted":true,"intakeStatus":"ready","notificationId":"n1","deliveryIds":["d1"]}}`)
		default:
			t.Error("unknown endpoint")
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	t.Setenv("NOTIFICATION_ENCORE_BASE_URL", srv.URL)
	t.Setenv("NOTIFICATION_SERVICE_TOKEN", identity)
	t.Setenv("NOTIFICATION_SOURCE_DEPLOYMENT_ID", "test-deploy")
	t.Setenv("NOTIFICATION_ENCORE_CA_FILE", "")
	n := NodeRedNotification{EventID: "e", GroupID: "policy", Subject: "temperature", Text: "36.2"}
	send := func(tenant string) error { return QueueNodeRedNotification(context.Background(), tenant, n) }
	if send("denied") == nil {
		t.Fatal("accepted wrong tenant")
	}
	for i := 0; i < 2; i++ {
		if err := send("demo"); err != nil {
			t.Fatal(err)
		}
	}
	n.Text = "changed"
	if !errors.Is(send("demo"), ErrNodeRedConflict) {
		t.Fatal("expected content conflict")
	}
	n.Text = "blocked"
	if send("demo") == nil {
		t.Fatal("blocked intake accepted")
	}
}
