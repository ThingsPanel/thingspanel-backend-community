package health

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestEncoreDegradedAndRecovery(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{`{"status":"degraded","database":"password=secret"}`, Critical},
		{`{"status":"ok"}`, Critical},
		{`{"status":"ok","database":"ok"}`, OK},
	} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v1/health" {
				t.Errorf("unexpected URL")
			}
			fmt.Fprint(w, tc.body)
		}))
		got := encore(context.Background(), s.URL)
		s.Close()
		if got.Status != tc.want || strings.Contains(got.Reason, "secret") {
			t.Fatal(got)
		}
	}
}

func TestStaleSnapshotAndDiskThresholds(t *testing.T) {
	old := latest.Load()
	defer latest.Store(old)
	s := summarize([]Item{storage(84.9)})
	latest.Store(&s)
	if Current(s.CheckedAt).Status != OK || Current(s.CheckedAt.Add(61*time.Second)).Status != Unknown {
		t.Fatal("stale status")
	}
	if storage(85).Status != Warning || storage(95).Status != Critical || summarize([]Item{storage(95), item("x", Unknown, "")}).Status != Critical {
		t.Fatal("severity")
	}
}

func TestHealthQueueAndProbePostgres(t *testing.T) {
	dsn := os.Getenv("TEST_BROKER_DATABASE_DSN")
	if dsn == "" {
		t.Skip("requires isolated TEST_BROKER_DATABASE_DSN")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	tx := db.Begin()
	defer tx.Rollback()
	exec := func(q string, args ...any) {
		t.Helper()
		if err := tx.Exec(q, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	exec("create temp table broker_ingress_receipts(state text,created_at timestamptz,processed_at timestamptz)")
	exec("create temp table broker_ingress_effects(state text,created_at timestamptz,effect_kind text,updated_at timestamptz default now())")
	exec("create temp table telemetry_current_datas(tenant_id text,device_id text,key text,number_v double precision)")
	ctx := context.Background()
	now := time.Now().UTC()
	check := func(k, status string) {
		t.Helper()
		if got, _ := queue(ctx, tx, k, now); got.Status != status {
			t.Fatal(got)
		}
	}
	check("ingress", OK)
	exec("insert into broker_ingress_receipts values ('pending',?)", now.Add(-45*time.Second))
	check("ingress", Warning)
	exec("update broker_ingress_receipts set state='dead'")
	check("ingress", Warning)
	exec("update broker_ingress_receipts set created_at=?, processed_at=?", now.Add(-time.Hour), now.Add(-recentFailureWindow))
	check("ingress", Warning)
	exec("update broker_ingress_receipts set processed_at=?", now.Add(-recentFailureWindow-time.Second))
	if live, past := queue(ctx, tx, "ingress", now); live.Status != OK || past == nil || *past.Value != 1 {
		t.Fatal(live, past)
	}
	exec("insert into broker_ingress_receipts values ('pending',?)", now.Add(-3*time.Minute))
	check("ingress", Critical)
	exec("update broker_ingress_receipts set state='processed'")
	check("ingress", OK)
	exec("insert into broker_ingress_effects values ('dispatching',?,'automation')", now.Add(-3*time.Minute))
	check("effects", Critical)
	exec("update broker_ingress_effects set state='completed'")
	check("effects", OK)
	exec("insert into broker_ingress_effects values ('failed',?,'automation')", now)
	check("effects", Warning)
	exec("insert into broker_ingress_effects values ('unknown',?,'automation',?),('failed',?,'other',?),('failed',?,'automation',?),('unknown',?,'automation',?)", now, now.Add(-time.Hour), now, now, now, now, now, now)
	if live, past := queue(ctx, tx, "effects", now); live.Status != Critical || *live.Value != 3 || past == nil || *past.Value != 1 {
		t.Fatal(live, past)
	}
	check("effects", Critical)
	probe := Canary{Enabled: true, Tenant: "tenant", Device: "device", User: "test", Broker: "fixture"}
	probe.publish = func(_ context.Context, n int64) bool {
		exec("insert into telemetry_current_datas values ('other','device','tp_probe',?),('tenant','device','tp_probe',?)", n, n-1)
		return true
	}
	short, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
	defer cancel()
	if got := probe.Check(short, tx); got.Status != Critical {
		t.Fatal(got)
	}
	probe.publish = func(_ context.Context, n int64) bool {
		exec("insert into telemetry_current_datas values ('tenant','device','tp_probe',?)", n)
		return true
	}
	if got := probe.Check(ctx, tx); got.Status != OK {
		t.Fatal(got)
	}
}

func TestMonitorWorkerAndMQTTRecovery(t *testing.T) {
	old := progress.Load()
	defer progress.Store(old)
	progress.Store(0)
	open := false
	m := Monitor{Readiness: func(context.Context) Report { return Report{Ready: true} }, MQTT: func() bool { return open }, Reliable: true}
	check := func(want string) {
		t.Helper()
		result := m.sample(context.Background())
		seen := 0
		for _, c := range result.Checks {
			if c.Key == "mqtt" || c.Key == "worker" {
				seen++
				if c.Status != want {
					t.Fatal(c)
				}
			}
		}
		if seen != 2 {
			t.Fatal(result)
		}
	}
	check(Critical)
	open = true
	MarkProgress()
	check(OK)
	m.MQTT = func() bool { panic("do not expose internal failure") }
	if s := m.sample(context.Background()); s.Status != Critical || s.Checks[0].Key != "monitor" {
		t.Fatal(s)
	}
}
