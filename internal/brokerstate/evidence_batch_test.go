package brokerstate

import (
	"context"
	"testing"
	"time"
)

func TestInspectBatchTenantAndReception(t *testing.T) {
	s := activityStore(t)
	configureActivity(t, s, "da", "ta", 2, 0)
	at := time.Now().UTC().Truncate(time.Microsecond)
	setActivity(t, s, "ta", "da", "da", "c", 1, at)
	rows, err := s.InspectBatch(context.Background(), "ta", []string{"da"})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Connectivity != "online" || rows[0].LastTelemetryAt == nil || !rows[0].LastTelemetryAt.Equal(at) {
		t.Fatalf("rows=%+v", rows)
	}
	single, err := s.InspectCurrent(context.Background(), "ta", "da")
	if err != nil || single.Status != rows[0].Connectivity {
		t.Fatalf("batch owner parity: %v %+v %+v", err, single, rows)
	}
	if err := s.db.Exec(`UPDATE broker_telemetry_activity SET observed_at=? WHERE tenant_id='ta' AND device_id='da'`, at.Add(-10*time.Second)).Error; err != nil {
		t.Fatal(err)
	}
	rows, err = s.InspectBatch(context.Background(), "ta", []string{"da"})
	if err != nil || rows[0].Connectivity != "offline" {
		t.Fatalf("heartbeat batch expired: %+v %v", rows, err)
	}
	if err := s.db.Exec(`UPDATE devices SET is_enabled='disabled' WHERE tenant_id='ta' AND id='da'`).Error; err != nil {
		t.Fatal(err)
	}
	rows, err = s.InspectBatch(context.Background(), "ta", []string{"da"})
	if err != nil || rows[0].Connectivity != "unknown" {
		t.Fatalf("disabled is not offline: %+v %v", rows, err)
	}

	if _, err = s.InspectBatch(context.Background(), "other", []string{"da"}); err != ErrDeviceUnavailable {
		t.Fatalf("foreign tenant: %v", err)
	}
	if _, err = s.InspectBatch(context.Background(), "ta", []string{"da", "da"}); err == nil {
		t.Fatal("duplicate accepted")
	}
}

func TestRestartCloseRequiresSameInstanceAndExpiredEvidence(t *testing.T) {
	s := activityStore(t)
	ctx := context.Background()
	old := observation("lost", 1, true)
	old.ObservedAt = time.Now().Add(-2 * time.Minute)
	if _, err := s.Apply(ctx, old); err != nil {
		t.Fatal(err)
	}
	if err := s.db.Exec("UPDATE broker_connection_observations SET received_at=observed_at WHERE connection_id='lost'").Error; err != nil {
		t.Fatal(err)
	}
	check := func(want string) {
		t.Helper()
		single, err := s.InspectCurrent(ctx, "ta", "da")
		if err != nil || single.Status != want || single.Fresh != (want != "unknown") {
			t.Fatalf("want %s got %+v %v", want, single, err)
		}
		batch, err := s.InspectBatch(ctx, "ta", []string{"da"})
		if err != nil || len(batch) != 1 || batch[0].Connectivity != want {
			t.Fatalf("want %s got %+v %v", want, batch, err)
		}
	}
	check("unknown")
	// A late packet from an earlier boot is fresh only by receipt.
	late := observation("late", 2, false)
	late.NodeBootID = "previous"
	late.ObservedAt = old.ObservedAt.Add(-time.Minute)
	if _, err := s.Apply(ctx, late); err != nil {
		t.Fatal(err)
	}
	check("unknown")
	for _, step := range []struct {
		instance, boot, id string
		online             bool
		seq                uint64
		want               string
	}{
		{"i", "boot", "sibling", false, 2, "unknown"},
		{"other", "restart", "foreign", false, 2, "unknown"},
		{"i", "restart", "new", true, 1, "online"},
		{"i", "restart", "another", true, 1, "online"},
		{"i", "restart", "new", false, 2, "online"},
		{"i", "restart", "another", false, 2, "offline"},
	} {
		o := observation(step.id, step.seq, step.online)
		o.BrokerInstance, o.NodeBootID = step.instance, step.boot
		if _, err := s.Apply(ctx, o); err != nil {
			t.Fatal(err)
		}
		check(step.want)
	}
	var n int64
	if err := s.db.Raw("SELECT count(*) FROM broker_connection_observations WHERE connection_id='lost' AND online AND event_seq=1").Scan(&n).Error; err != nil || n != 1 {
		t.Fatalf("lost original evidence: %d %v", n, err)
	}
	if err := s.db.Exec("UPDATE broker_connection_observations SET received_at=now() WHERE connection_id='lost'").Error; err != nil {
		t.Fatal(err)
	}
	check("unknown")
}

func TestInspectBatchDelegatedRootDoesNotLeakQueryState(t *testing.T) {
	s, o := delegatedStateFixture(t)
	ctx := context.Background()
	o.Principal.DeviceID = "root"
	o.RouteEpoch = 9
	o.Delegation.TargetDeviceID = "root"
	o.Delegation.TargetRouteEpoch = 9
	if _, err := s.Apply(ctx, o); err != nil {
		t.Fatal(err)
	}
	rows, err := s.InspectBatch(ctx, "ta", []string{"root", "da"})
	if err != nil || len(rows) != 2 || rows[0].Connectivity != "online" {
		t.Fatalf("batch evidence: %+v %v", rows, err)
	}
	evidence, err := s.InspectCurrent(ctx, "ta", "root")
	if err != nil || evidence.Status != "online" {
		t.Fatalf("individual evidence: %+v %v", evidence, err)
	}
}
