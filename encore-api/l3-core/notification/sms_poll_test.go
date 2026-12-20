package notification

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"encore.app/l3-core/notification/contract"
)

func TestSMSReceiptQueryBindsProviderAndDelivery(t *testing.T) {
	for _, mode := range []string{"pending", "delivered", "failed", "wrong_delivery", "wrong_provider", "error"} {
		t.Run(mode, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "POST" || r.URL.Path != "/v1/query-receipt" || r.Header.Get("Authorization") != "Bearer fixture" {
					t.Error("unexpected query route")
				}
				if mode == "pending" {
					w.WriteHeader(204)
					return
				}
				if mode == "error" {
					w.WriteHeader(502)
					return
				}
				id, biz, status := "delivery", "biz", "delivered"
				switch mode {
				case "wrong_delivery":
					id = "another"
				case "wrong_provider":
					biz = "other"
				case "failed":
					status = "failed"
				}
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode(contract.PluginReceiptV1{EventID: strings.Repeat("a", 64), DeliveryID: &id, ProviderMessageID: biz, Status: status, OccurredAt: time.Now().UTC().Format(time.RFC3339)})
			}))
			defer srv.Close()
			c, err := NewSafePluginClient(PluginHTTPOptions{TestMode: true, AllowHTTPTestOrigin: true, Timeout: time.Second})
			if err != nil {
				t.Fatal(err)
			}
			event, err := c.querySMS(context.Background(), PluginRuntime{Origin: srv.URL, AuthSecret: "fixture"}, smsReceiptQuery{DeliveryID: "delivery", ProviderMessageID: "biz"})
			switch mode {
			case "pending":
				if err != nil || event != nil {
					t.Fatal("pending must not finalize")
				}
			case "delivered", "failed":
				if err != nil || event == nil || event.Status != mode {
					t.Fatal("lost terminal receipt", err)
				}
			default:
				if err == nil || event != nil {
					t.Fatal("accepted unmatched response")
				}
			}
		})
	}
}

func TestSMSReceiptLeaseSurvivesRestart(t *testing.T) {
	ctx := context.Background()
	store, db := newMigratedTestStore(t)
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q smsReceiptQuery
		if json.NewDecoder(r.Body).Decode(&q) != nil || q.Phone != "13800138000" || q.Config["token"] != "fixture-worker-secret" || q.ProviderMessageID != "biz" {
			t.Error("wrong snapshot")
		}
		calls++
		if calls == 1 {
			w.WriteHeader(204)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(contract.PluginReceiptV1{EventID: strings.Repeat("b", 64), DeliveryID: &q.DeliveryID, ProviderMessageID: q.ProviderMessageID, Status: "delivered", OccurredAt: time.Now().UTC().Format(time.RFC3339)})
	}))
	defer server.Close()
	tenant := "sms-tenant"
	registrationID := "thingspanel.aliyunsms"
	manifest := contract.PluginManifestV1{
		APIVersion: "1.0", PluginID: registrationID, Name: "Worker fixture", PluginVersion: "1.0.2",
		Channels: []contract.Channel{contract.ChannelSMS}, ContentModes: []string{"text"},
		ConfigSchema: json.RawMessage(`{"type":"object"}`), RecipientSchema: json.RawMessage(`{"type":"object"}`),
		SecretFields: []string{"token"},
	}
	plugin, err := store.RegisterPlugin(ctx, tenant, "worker-reg-"+uuid.NewString(), strings.Repeat("a", 64), contract.PluginRegistration{
		PluginID: manifest.PluginID, PluginVersion: manifest.PluginVersion, Origin: server.URL,
		AuthSecret: "fixture-worker-auth", ManifestDigest: strings.Repeat("b", 64),
	}, manifest)
	if err != nil {
		t.Fatalf("register worker fixture plugin: %v", err)
	}
	grantFixturePlugin(t, store, tenant, plugin.ID)
	created, err := store.CreateInstance(ctx, tenant, "worker-instance-"+uuid.NewString(), strings.Repeat("c", 64), contract.InstanceCreate{
		PluginRegistrationID: plugin.ID, Name: "worker fixture", Channel: contract.ChannelSMS,
		Config: json.RawMessage(`{"region":"fixture"}`), ProviderIdentity: map[string]string{"account": "fixture"},
	}, map[string]string{"token": "fixture-worker-secret"})
	if err != nil {
		t.Fatalf("create worker fixture instance: %v", err)
	}
	enabled := true
	if _, err := store.UpdateInstance(ctx, tenant, created.ID, "worker-enable-"+uuid.NewString(), strings.Repeat("d", 64), contract.InstanceUpdate{ExpectedVersion: 1, Enabled: &enabled}); err != nil {
		t.Fatalf("enable worker fixture instance: %v", err)
	}
	instance := created.ID
	text := "fixture"
	_, err = store.AcceptSubmission(ctx, tenant, "sms-send-test-001", strings.Repeat("a", 64), contract.NotificationSubmit{Source: contract.SourceRef{Type: "test", ID: "sms-fixture"}, ExpiresAt: time.Now().Add(time.Hour).UTC().Format(time.RFC3339), Deliveries: []contract.SubmitDelivery{{InstanceID: instance, Recipient: contract.Recipient{Kind: "phone", Address: "13800138000"}, Content: contract.Content{Kind: "text", Text: &text}}}})
	if err != nil {
		t.Fatal(err)
	}
	claims, err := store.ClaimDeliveries(ctx, 1, time.Minute)
	if err != nil || len(claims) != 1 {
		t.Fatal(err, len(claims))
	}
	claim := claims[0]
	biz := "biz"
	err = store.FinishDelivery(ctx, DeliveryFinish{TenantID: tenant, DeliveryID: claim.DeliveryID, AttemptID: claim.AttemptID, LeaseToken: claim.LeaseToken, Result: contract.PluginSendResultV1{DeliveryID: claim.DeliveryID, Outcome: "accepted", ProviderMessageID: &biz, ReceiptExpected: true}, FinishedAt: time.Now().UTC()})
	if err != nil {
		t.Fatal(err)
	}
	c, err := NewSafePluginClient(PluginHTTPOptions{TestMode: true, AllowHTTPTestOrigin: true, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"notification_instances", "notification_plugin_grants"} {
		if _, err = db.Exec("UPDATE " + table + " SET enabled=false"); err != nil {
			t.Fatal(err)
		}
		if err = store.pollSMS(ctx, c); err == nil || calls != 0 {
			t.Fatal("disabled scope queried", err, calls)
		}
		if _, err = db.Exec("UPDATE " + table + " SET enabled=true"); err != nil {
			t.Fatal(err)
		}
		if _, err = db.Exec("UPDATE notification_deliveries SET next_attempt_at=NULL"); err != nil {
			t.Fatal(err)
		}
	}
	if err = store.pollSMS(ctx, c); err != nil {
		t.Fatal(err)
	}
	restarted, err := NewStore(StoreOptions{DB: db, Protector: store.protector})
	if err != nil {
		t.Fatal(err)
	}
	if err = restarted.pollSMS(ctx, c); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("lease lost", err)
	}
	if _, err = db.Exec(`UPDATE notification_deliveries SET next_attempt_at=NOW()-interval '1 second'`); err != nil {
		t.Fatal(err)
	}
	if err = restarted.pollSMS(ctx, c); err != nil {
		t.Fatal(err)
	}
	if err = restarted.pollSMS(ctx, c); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("terminal delivery polled", err)
	}
	var status string
	var count int
	if err = db.QueryRow(`SELECT delivery_status,attempt_count FROM notification_deliveries`).Scan(&status, &count); err != nil || status != "delivered" || count != 1 || calls != 2 {
		t.Fatal(status, count, calls, err)
	}
}
