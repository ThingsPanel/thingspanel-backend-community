package brokerstate

import (
	"context"
	"slices"
	"testing"
	"time"
)

// Reproduce both sources of work: keys persisted before a topology change and
// deadlines that would otherwise put those same devices straight back on the queue.
func TestPendingCurrentEligibilityAndRecovery(t *testing.T) {
	s := activityStore(t)
	ctx := context.Background()
	exec := func(sql string) {
		t.Helper()
		if err := s.db.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	check := func(want ...string) {
		t.Helper()
		keys, err := s.PendingCurrent(ctx, 256)
		if err != nil {
			t.Fatal(err)
		}
		if len(keys) != len(want) {
			t.Fatalf("got %d keys, want %v", len(keys), want)
		}
		for _, k := range keys {
			if k.TenantID != "ta" || !slices.Contains(want, k.DeviceID) {
				t.Fatalf("unexpected key %+v, want %v", k, want)
			}
		}
	}
	exec(`INSERT INTO devices(id,tenant_id,is_enabled,activate_flag,device_number,voucher,is_online,parent_id)
 VALUES ('g1','ta','enabled','active','n-g1','{}',0,NULL),
        ('g2','ta','enabled','active','n-g2','{}',0,NULL),
        ('child','ta','enabled','active','n-child','{}',0,'g2'),
        ('live','ta','enabled','active','n-live','{}',0,NULL);
 INSERT INTO broker_transport_bindings VALUES ('ta','g1','c',1,'active'),('ta','g2','c',1,'active'),('ta','live','c',1,'active');
 UPDATE devices SET is_enabled='disabled' WHERE id='da';`)
	for _, id := range []string{"da", "g2", "child", "live"} {
		root := id
		if id == "g2" || id == "child" {
			root = "g1"
		}
		setActivity(t, s, "ta", id, root, "c", 1, time.Now().UTC())
	}
	exec(`INSERT INTO broker_state_projection_queue(tenant_id,device_id,updated_at)
 VALUES ('ta','da',now()-interval '2 days'),('ta','g2',now()-interval '1 day'),('other','live',now())`)
	check("live")
	if n := countActivityRows(t, s, "broker_state_projection_queue", "device_id=?", "child"); n != 0 {
		t.Fatal("obsolete child deadline was enqueued")
	}
	keys, err := s.PendingCurrent(ctx, 1)
	if err != nil || len(keys) != 1 || keys[0].DeviceID != "live" {
		t.Fatalf("ineligible keys starved the page: %+v %v", keys, err)
	}
	exec(`UPDATE devices SET is_enabled='enabled' WHERE id='da';
 UPDATE devices SET parent_id='g1' WHERE id='g2'`)
	check("da", "g2", "child", "live")
	exec(`UPDATE devices SET activate_flag='inactive' WHERE id='g2';
 UPDATE broker_transport_bindings SET phase='connecting' WHERE device_id='da'`)
	check("live")
	exec(`UPDATE devices SET activate_flag='active',parent_id='child' WHERE id='g2';
 UPDATE broker_transport_bindings SET phase='active' WHERE device_id='da'`)
	check("da", "live")
	exec(`UPDATE devices SET parent_id=NULL WHERE id='g2'`)
	setActivity(t, s, "ta", "g2", "g2", "c", 1, time.Now().UTC())
	setActivity(t, s, "ta", "child", "g2", "c", 1, time.Now().UTC())
	check("da", "g2", "child", "live")
	if n := countActivityRows(t, s, "broker_telemetry_activity", "tenant_id=?", "ta"); n != 4 {
		t.Fatal("scheduler removed telemetry evidence")
	}
}

func TestPendingCurrentBacklogAndSocketRecovery(t *testing.T) {
	s := activityStore(t)
	ctx := context.Background()
	exec := func(sql string) {
		t.Helper()
		if err := s.db.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	// A connection observation may be the only evidence. During a route switch
	// it must remain durable, then be picked up even without new telemetry.
	exec(`UPDATE broker_transport_bindings SET phase='connecting' WHERE device_id='da'`)
	if _, err := s.Apply(ctx, observation("socket", 1, true)); err != nil {
		t.Fatal(err)
	}
	if keys, err := s.PendingCurrent(ctx, 1); err != nil || len(keys) != 0 {
		t.Fatalf("connecting route selected: %v %v", keys, err)
	}
	exec(`UPDATE broker_transport_bindings SET phase='active' WHERE device_id='da'`)
	if keys, err := s.PendingCurrent(ctx, 1); err != nil || len(keys) != 1 || keys[0].DeviceID != "da" {
		t.Fatalf("socket key lost on reconnect: %v %v", keys, err)
	}
	if out, err := s.ProjectCurrent(ctx, "ta", "da"); err != nil || !out.Changed || out.Status != "online" {
		t.Fatalf("socket projection failed: %s %v", out.Status, err)
	}

	setActivity(t, s, "ta", "da", "da", "c", 1, time.Now().UTC())
	exec(`INSERT INTO devices(id,tenant_id,is_enabled,activate_flag,device_number,voucher,is_online)
 SELECT 'old-'||n,'ta','disabled','active','old-'||n,'{}',0 FROM generate_series(1,257) n;
 INSERT INTO broker_transport_bindings
 SELECT 'ta','old-'||n,'c',1,'active' FROM generate_series(1,257) n;
 INSERT INTO broker_telemetry_activity(tenant_id,device_id,transport_device_id,broker_cell,route_epoch,receipt_id,observed_at,next_check_at)
 SELECT 'ta','old-'||n,'old-'||n,'c',1,a.receipt_id,a.observed_at,now()-interval '1 day'
 FROM broker_telemetry_activity a CROSS JOIN generate_series(1,257) n WHERE a.device_id='da';`)
	if keys, err := s.PendingCurrent(ctx, 1); err != nil || len(keys) != 1 || keys[0].DeviceID != "da" {
		t.Fatalf("valid deadline starved behind disabled devices: %v %v", keys, err)
	}
	if n := countActivityRows(t, s, "broker_state_projection_queue", "tenant_id=?", "ta"); n != 1 {
		t.Fatalf("unrunnable work was added to the queue: %d", n)
	}
}
