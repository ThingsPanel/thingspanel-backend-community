package runtime

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"encore.app/automation/domain"
	"encore.app/automation/ports"
	"encore.app/automation/store"

	alarms "github.com/ThingsPanel/thingspanel-common-components/pkg/alarmnotification"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

type frozenNotifier struct {
	calls  int
	result ports.NotificationResult
}

func (n *frozenNotifier) Submit(_ context.Context, req ports.NotificationRequest) (ports.NotificationResult, error) {
	n.calls++
	return n.result, nil
}

// Only run against the opt-in local fixture. The connection uses temporary
// copies of the automation tables and can never write to the public tables.
func TestNotificationTerminalReplay(t *testing.T) {
	dsn := os.Getenv("AUTOMATION_NOTIFY_TEST_DSN")
	if dsn == "" {
		t.Skip("requires local automation fixture")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil || cfg.Host != "127.0.0.1" || cfg.Port != 5432 || cfg.Database != "automation" || cfg.User != "notification_test" {
		t.Fatal("unexpected test database")
	}
	cfg.RuntimeParams["search_path"] = "pg_temp"
	db := stdlib.OpenDB(*cfg)
	db.SetMaxOpenConns(1)
	defer db.Close()
	for _, name := range []string{"auto_runs", "auto_steps", "auto_outbox"} {
		if _, err = db.Exec("CREATE TEMP TABLE " + name + " (LIKE public." + name + " INCLUDING ALL)"); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	for _, tc := range []struct {
		state, reason, status string
		policy                string
		want                  stepOutcome
		count                 int
	}{
		{ports.NotificationAccepted, "ready", "handed_off", "policy", stepOK, 1},
		{ports.NotificationFailed, "group_revision_unavailable", "failed", "policy", stepFailed, 1},
		{ports.NotificationProviderUnknown, "unknown", "provider_unknown", "policy", stepOK, 1},
		{"", "", "failed", "", stepFailed, 0},
	} {
		run := &store.Run{ID: NewID(), TenantID: "A"}
		n := &frozenNotifier{result: ports.NotificationResult{State: tc.state, Message: tc.reason, NotificationID: "N61"}}
		rt := New(store.New(db), nil, n, nil, nil)
		step := domain.Step{Kind: domain.StepNotify, NotificationPolicyID: tc.policy, Value: "demo"}
		for attempt := 0; attempt < 2; attempt++ {
			sid, _, err := rt.ensureStep(ctx, run, 0, "notify")
			if err != nil {
				t.Fatal(err)
			}
			got, err := rt.performNotify(ctx, run, sid, step, 0)
			if err != nil || got != tc.want || n.calls != tc.count {
				t.Fatalf("attempt %d: %s %d %v", attempt, got, n.calls, err)
			}
			var status string
			var raw []byte
			if err := db.QueryRow("SELECT status,detail FROM auto_steps WHERE id=$1", sid).Scan(&status, &raw); err != nil {
				t.Fatal(err)
			}
			var detail map[string]any
			if json.Unmarshal(raw, &detail) != nil || status != tc.status || tc.count > 0 && detail["notification_id"] != "N61" {
				t.Fatalf("%s %s", status, raw)
			}
		}
		if tc.count > 0 {
			// A forged tenant must not recover another tenant's terminal proof.
			other := &store.OutboxItem{ID: NewID(), TenantID: "B", RunID: run.ID, Kind: "notification", IdempotencyKey: rt.stepKey(run, 0) + ":notify", Payload: []byte("{}")}
			ok, state, ref, _, err := rt.enqueueAndDispatch(ctx, other)
			if err != nil || ok || state != "failed" || ref != "" || n.calls != 1 {
				t.Fatalf("cross-tenant replay: %v %s %s %v", ok, state, ref, err)
			}
		}
	}
}

func TestNotificationRetryIsBoundedByExpiry(t *testing.T) {
	now := time.Now()
	end := now.Add(time.Hour)
	for _, tc := range []struct{ attempt, seconds int }{{0, 5}, {1, 5}, {2, 10}, {5, 80}, {100, 160}} {
		if delay := alarms.NotificationRetryAt(now, end, tc.attempt).Sub(now); delay != time.Duration(tc.seconds)*time.Second {
			t.Fatalf("attempt %d delay %v", tc.attempt, delay)
		}
	}
	if !alarms.NotificationRetryAt(now, now.Add(time.Second), 3).Equal(now.Add(time.Second)) {
		t.Fatal("retry past expiry")
	}
}
