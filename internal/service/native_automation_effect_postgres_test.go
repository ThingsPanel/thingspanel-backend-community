package service

import (
	"context"
	"errors"
	"project/internal/automationbridge"
	"testing"
)

func TestPostgresNativeEffectRetryKeepsIdentityAndDoesNotRunLegacy(t *testing.T) {
	db := automationPG(t)
	fixture := seedAutomationFixture(t, db)
	var deliveries []automationbridge.Uplink
	deliver := func(ctx context.Context, event automationbridge.Uplink) error {
		deliveries = append(deliveries, event)
		// A separate transaction can lock the effect: no network call may retain it.
		var one int
		if err := db.WithContext(ctx).Raw("SELECT 1 FROM broker_ingress_effects WHERE id=? FOR UPDATE NOWAIT", fixture.effect).Scan(&one).Error; err != nil {
			t.Errorf("effect lock held during HTTP: %v", err)
		}
		if len(deliveries) == 1 {
			return errors.New("simulated response loss")
		}
		return nil
	}
	if worked, err := ProcessBrokerNativeAutomationEffect(context.Background(), db, fixture.cell, deliver); !worked || err == nil {
		t.Fatal("transport failure was not visible")
	}
	if err := db.Exec("UPDATE broker_ingress_effects SET retry_after=now() WHERE id=?", fixture.effect).Error; err != nil {
		t.Fatal(err)
	}
	if worked, err := ProcessBrokerNativeAutomationEffect(context.Background(), db, fixture.cell, deliver); !worked || err != nil {
		t.Fatalf("retry failed: %v", err)
	}
	if len(deliveries) != 2 || deliveries[0].MessageID != fixture.effect || deliveries[0] != deliveries[1] || deliveries[0].TenantID != fixture.tenant {
		t.Fatal("delivery identity changed across retry")
	}
	var effect automationEffect
	db.Where("id=?", fixture.effect).Take(&effect)
	if effect.State != "completed" {
		t.Fatalf("effect state %s", effect.State)
	}
	var legacyActions int64
	db.Table("broker_automation_actions").Where("effect_id=?", fixture.effect).Count(&legacyActions)
	if legacyActions != 0 {
		t.Fatal("new engine also ran the legacy planner")
	}
}

func TestPostgresNativeEffectRecoversExpiredLease(t *testing.T) {
	db := automationPG(t)
	f := seedAutomationFixture(t, db)
	db.Exec("UPDATE broker_ingress_effects SET state='dispatching',attempts=1,retry_after=now()-interval '1 second' WHERE id=?", f.effect)
	delivered := false
	worked, err := ProcessBrokerNativeAutomationEffect(context.Background(), db, f.cell, func(_ context.Context, e automationbridge.Uplink) error {
		delivered = true
		if e.MessageID != f.effect {
			t.Error("recovered lease changed event identity")
		}
		return nil
	})
	if !worked || err != nil || !delivered {
		t.Fatalf("lease recovery failed: %v", err)
	}
}

func TestPostgresNativeEffectFencesChangedTransport(t *testing.T) {
	db := automationPG(t)
	f := seedAutomationFixture(t, db)
	db.Exec("UPDATE broker_transport_bindings SET route_epoch=route_epoch+1 WHERE device_id=?", f.device)
	_, err := ProcessBrokerNativeAutomationEffect(context.Background(), db, f.cell, func(context.Context, automationbridge.Uplink) error {
		t.Fatal("fenced source reached Encore")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var e automationEffect
	db.Where("id=?", f.effect).Take(&e)
	if e.State != "fenced" {
		t.Fatalf("state=%s", e.State)
	}
}

func TestPostgresNativeReliableEventSeparatesIdentifierFromParams(t *testing.T) {
	db := automationPG(t)
	f := seedAutomationFixture(t, db)
	if err := db.Exec(`UPDATE broker_ingress_effects SET payload = payload::jsonb || '{"trigger_param_type":"EVT","trigger_values":{"sensor_test":"{\"message\":\"match\"}"}}'::jsonb WHERE id=?`, f.effect).Error; err != nil {
		t.Fatal(err)
	}
	worked, err := ProcessBrokerNativeAutomationEffect(context.Background(), db, f.cell, func(_ context.Context, event automationbridge.Uplink) error {
		if event.Class != "event" || event.Values != `{"identify":"sensor_test"}` || event.Params != `{"message":"match"}` {
			t.Fatalf("wrong event payload %+v", event)
		}
		return nil
	})
	if !worked || err != nil {
		t.Fatalf("event delivery failed: %v", err)
	}
}

func TestPostgresNativeBatchExpiredPrefix(t *testing.T) {
	db := automationPG(t)
	f := seedAutomationFixture(t, db)
	if err := db.Exec("UPDATE broker_ingress_effects SET created_at=now()-interval '3 minutes' WHERE id=?", f.effect).Error; err != nil {
		t.Fatal(err)
	}
	if ok, err := ProcessNativeAutomationBatch(context.Background(), db, f.cell, nil); !ok || err != nil {
		t.Fatalf("expired dispatch: %v %v", ok, err)
	}
	var count int64
	if err := db.Table("broker_ingress_effects").Where("id=? AND state='fenced' AND attempts=0 AND last_error='automation trigger outside execution window'", f.effect).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("missing fence %v %d", err, count)
	}
}

func TestPostgresNativeReceiptReference(t *testing.T) {
	db := automationPG(t)
	f := seedAutomationFixture(t, db)
	if err := db.Exec("UPDATE broker_ingress_receipts SET stream='telemetry_sample',payload=? WHERE id=?", []byte(`{"temp":23}`), f.receipt).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`UPDATE broker_ingress_effects SET payload=(payload-'trigger_values') || '{"trigger_param_type":"TEL","receipt_values":true}'::jsonb WHERE id=?`, f.effect).Error; err != nil {
		t.Fatal(err)
	}
	called := false
	_, err := ProcessBrokerNativeAutomationEffect(context.Background(), db, f.cell, func(_ context.Context, e automationbridge.Uplink) error {
		called = true
		if e.Values != `{"temp":23}` || e.Class != "telemetry" {
			t.Fatalf("wrong event: %+v", e)
		}
		return nil
	})
	if !called || err != nil {
		t.Fatalf("missing delivery: %v", err)
	}
}

func TestPostgresNativeFanoutRetry(t *testing.T) {
	db := automationPG(t)
	f := seedAutomationFixture(t, db)
	if e := db.Exec("UPDATE broker_ingress_receipts SET stream='telemetry_sample' WHERE id=?", f.receipt).Error; e != nil {
		t.Fatal(e)
	}
	if e := db.Exec("INSERT INTO broker_telemetry_fanout(tenant_id,broker_cell,receipt_ids,point_count,payload_bytes) VALUES(?,?,ARRAY[?::uuid],1,2)", f.tenant, f.cell, f.receipt).Error; e != nil {
		t.Fatal(e)
	}
	calls := 0
	var first string
	deliver := func(ctx context.Context, events []automationbridge.Uplink) error {
		calls++
		if len(events) != 1 || events[0].DeviceID != f.device {
			t.Fatal("unexpected batch")
		}
		if calls == 1 {
			first = events[0].MessageID
			if e := db.Exec("UPDATE broker_telemetry_fanout SET history_at=now()").Error; e != nil {
				t.Fatal(e)
			}
			return errors.New("response lost")
		}
		if first != events[0].MessageID {
			t.Fatal("changed identity")
		}
		return nil
	}
	if _, e := ProcessFanout(context.Background(), db, f.cell, deliver); e == nil {
		t.Fatal("expected error")
	}
	if ok, e := ProcessFanout(context.Background(), db, f.cell, deliver); !ok || e != nil {
		t.Fatal(ok, e)
	}
	if ok, e := ProcessFanout(context.Background(), db, f.cell, deliver); ok || e != nil || calls != 2 {
		t.Fatal(ok, e, calls)
	}
	var n int64
	if e := db.Table("broker_telemetry_fanout").Where("history_at is not null AND automation_at is not null").Count(&n).Error; e != nil || n != 1 {
		t.Fatal(n, e)
	}
}
