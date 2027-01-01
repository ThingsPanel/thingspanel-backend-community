package automation

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"encore.app/automation/domain"
	"encore.app/automation/ports"
	"encore.app/automation/runtime"
	"encore.app/l3-core/notification"
	"encore.app/l3-core/notification/contract"
	"encore.app/notification-adapters/smtp"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"strings"
	"testing"
	"time"
)

type roomSender func(context.Context, contract.PluginSendRequestV1) (contract.PluginSendResultV1, error)

func (s roomSender) Send(c context.Context, r contract.PluginSendRequestV1) (contract.PluginSendResultV1, error) {
	return s(c, r)
}
func TestModbusRoomTLS(t *testing.T) {
	e := newEnv(t)
	n := &scriptedNotifier{}
	send, total := smtp.RoomSender(t)
	fixture := notification.WorkerFixtureDB(t, e.st.DB, e.tenant)
	core := fixture.Core()
	events := map[string]contract.SourceEventV1{}
	ids := []string{}
	ctx := context.Background()
	sender := roomSender(func(_ context.Context, d contract.PluginSendRequestV1) (contract.PluginSendResultV1, error) {
		event := events[d.DeliveryID]
		result := contract.PluginSendResultV1{DeliveryID: d.DeliveryID}
		if d.InstanceID != fixture.Instance || d.Recipient.Address != "room@local.invalid" || d.Content.Title == nil || d.Content.Text == nil || *d.Content.Title != event.Payload.Subject || *d.Content.Text != event.Payload.Text {
			return result, fmt.Errorf("plan content mismatch: %v", d)
		}
		raw, err := send(d.DeliveryID, *d.Content.Title, *d.Content.Text)
		if err != nil {
			return result, err
		}
		if raw == "retry" {
			t.Log("retryable SMTP rejection before DATA")
			result.Outcome = "rejected"
			result.Error = &contract.PluginDeliveryErrorV1{Code: "temporary_failure", Retryable: true}
			return result, nil
		}
		m, err := mail.ReadMessage(strings.NewReader(raw))
		if err != nil {
			return result, err
		}
		subject, _ := new(mime.WordDecoder).DecodeHeader(m.Header.Get("Subject"))
		body, err := io.ReadAll(base64.NewDecoder(base64.StdEncoding, m.Body))
		if err != nil || m.Header.Get("To") != "<room@local.invalid>" || subject != *d.Content.Title || string(body) != *d.Content.Text {
			return result, fmt.Errorf("received content mismatch")
		}
		var variables map[string]any
		b, _ := json.Marshal(event.Payload.Variables)
		json.Unmarshal(b, &variables)
		_, _ = n.Submit(context.Background(), ports.NotificationRequest{TenantID: event.TenantID, PolicyID: event.NotificationGroupID, ActionID: event.ActionID, Subject: subject, Text: string(body), Variables: variables})
		t.Logf("TLS SMTP received %s %q episode=%s action=%s", variables["kind"], subject, variables["episode_id"], event.ActionID)
		result.Outcome = "accepted"
		return result, nil
	})
	worker, err := notification.NewWorker(notification.WorkerOptions{Store: fixture.Store, Sender: sender, Concurrency: 1})
	if err != nil {
		t.Fatal(err)
	}
	identity, lease := strings.Repeat("i", 48), strings.Repeat("l", 48)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/internal/notification/source-credentials" && r.Header.Get("Authorization") == "Bearer "+identity {
			json.NewEncoder(w).Encode(map[string]any{"code": 200, "data": map[string]any{"tenantId": e.tenant, "deploymentId": "room", "purpose": "source", "expiresAt": time.Now().Add(10 * time.Minute), "credential": lease}})
			return
		}
		var ev contract.SourceEventV1
		if r.URL.Path != "/api/v2/notification-ingress/events" || r.Header.Get("Authorization") != "Bearer "+lease || json.NewDecoder(r.Body).Decode(&ev) != nil {
			w.WriteHeader(403)
			return
		}
		res, err := core.ReceiveSourceEvent(r.Context(), notification.SourcePrincipal{DeploymentID: "room", TenantIDs: []string{e.tenant}}, r.Header.Get("Idempotency-Key"), ev)
		if err != nil {
			t.Errorf("core: %v", err)
			w.WriteHeader(500)
			return
		}
		if len(res.DeliveryIDs) != 1 {
			t.Errorf("unexpected receipt: %+v", res)
			w.WriteHeader(500)
			return
		}
		// Replaying the identical source event must reuse the persisted request.
		replay, err := core.ReceiveSourceEvent(r.Context(), notification.SourcePrincipal{DeploymentID: "room", TenantIDs: []string{e.tenant}}, r.Header.Get("Idempotency-Key"), ev)
		if err != nil || replay.NotificationID != res.NotificationID || len(replay.DeliveryIDs) != 1 || replay.DeliveryIDs[0] != res.DeliveryIDs[0] {
			t.Errorf("source replay changed request or delivery: %v", err)
			w.WriteHeader(500)
			return
		}
		events[res.DeliveryIDs[0]] = ev
		ids = append(ids, res.NotificationID)
		w.WriteHeader(202)
		json.NewEncoder(w).Encode(map[string]any{"code": 202, "data": res})
	}))
	defer srv.Close()
	e.withNotifier(ports.NewHTTPNotificationOwner(ports.Config{NotificationURL: srv.URL, DeploymentID: "room", Timeout: 10 * time.Second, NotificationServiceIdentity: identity}))
	rule := e.alarmPolicy(func(d *domain.Definition) {
		d.TriggerScope = &domain.TriggerScope{DeviceIDs: []string{e.dev1}}
		d.Targets.MaxTargets = 1
		d.Steps = []domain.Step{}
		d.Alarm.Key = ""
		d.Alarm.NotifyPolicyID = fixture.GroupID
		c := &d.Recovery.Groups[0].Conditions[0]
		c.Operator = domain.OpLte
		c.Value = "30"
	})
	check := func(device string, value float64, active bool, count int) {
		t.Helper()
		e.advance(10 * time.Second)
		e.ingest(runtime.NewID(), device, "temperature", value, "")
		e.advance(time.Second)
		e.tick()
		if _, err := worker.RunOnce(ctx); err != nil {
			t.Fatal(err)
		}
		if count == 1 && n.count() == 0 {
			if len(ids) == 0 {
				t.Fatal("no receipt")
			}
			view, err := fixture.Store.GetNotification(ctx, e.tenant, ids[0])
			if err != nil || len(view.Deliveries) != 1 || view.Deliveries[0].AttemptCount != 1 || view.Deliveries[0].DispatchStatus != contract.DispatchQueued {
				t.Fatalf("retry not persisted %+v %v", view, err)
			}
			t.Log("readback queued attempt 1")
			time.Sleep(1200 * time.Millisecond)
			worker, err = notification.NewWorker(notification.WorkerOptions{Store: fixture.Store, Sender: sender, Concurrency: 1})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := worker.RunOnce(ctx); err != nil {
				t.Fatal(err)
			}
		}
		episodes, err := e.st.ListEpisodes(e.ctx(), e.tenant, rule.ID, "", "active", 10)
		if err != nil || active && (len(episodes) != 1 || episodes[0].SubjectID != e.dev1) || !active && len(episodes) != 0 || n.count() != count {
			t.Fatalf("active=%d deliveries=%d err=%v", len(episodes), n.count(), err)
		}
		t.Logf("control=%v temperature=%.1f active=%d deliveries=%d", device == e.dev2, value, len(episodes), n.count())
	}
	check(e.dev2, 41, false, 0)
	check(e.dev1, 24, false, 0)
	for i := 0; i < 3; i++ {
		check(e.dev1, 32, true, 1)
	}
	check(e.dev2, 20, true, 1)
	check(e.dev1, 30, false, 2)
	check(e.dev1, 24, false, 2)
	if len(ids) != 2 {
		t.Fatalf("expected two source notifications, got %d", len(ids))
	}
	for i, kind := range []string{"qualified", "clear"} {
		view, err := fixture.Store.GetNotification(ctx, e.tenant, ids[i])
		if err != nil || len(view.Deliveries) != 1 || view.Deliveries[0].AttemptCount != 2-i || view.Deliveries[0].DispatchStatus != contract.DispatchAccepted || view.PolicyID != fixture.GroupID || view.PolicyRevision != 1 {
			t.Fatalf("final readback %+v %v", view, err)
		}
		t.Logf("persisted %s status=%s attempts=%d", kind, view.Deliveries[0].DispatchStatus, view.Deliveries[0].AttemptCount)
		req := n.at(i)
		v := req.Variables
		id, _ := v["transition_id"].(string)
		if id == "" || v["kind"] != kind || v["subject_id"] != e.dev1 || req.PolicyID != fixture.GroupID || req.UseDefault || req.TenantID != e.tenant || req.Text == "" || req.Subject == "" {
			t.Fatalf("unexpected delivery %d: %+v", i, req)
		}
		if row := e.outboxByKey("alarm:" + id + ":notify"); row.State != "handed_off" {
			t.Fatalf("outbox %s: %s", kind, row.State)
		}
	}
	if n.at(0).Variables["episode_id"] == nil || n.at(0).Variables["episode_id"] != n.at(1).Variables["episode_id"] || n.at(0).ActionID == n.at(1).ActionID {
		t.Fatal("alarm and recovery correlation failed")
	}
	if total() != 2 {
		t.Fatal("SMTP message count", total())
	}
}
