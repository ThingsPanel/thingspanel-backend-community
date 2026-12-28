package storage

import (
	"github.com/google/uuid"
	"testing"
)

func TestTrustedTelemetrySplitReplay(t *testing.T) {
	f := newTelemetryBrokerFixture(t)
	batch := func(ts int64, v float64) []TelemetryData {
		return []TelemetryData{{TenantID: "tenant", DeviceID: "sensor", Key: "temp", TS: ts, NumberV: &v}}
	}
	newer, retry, older := batch(2000, 23), batch(2000, 99), batch(1000, 10)
	if err := enqueuePoints(f.db, newer); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Exec("UPDATE broker_telemetry_batches SET history_done=true").Error; err != nil {
		t.Fatal(err)
	}
	if _, err := projectPoints(f.db, true); err == nil {
		t.Fatal("projected absent history")
	}
	if err := f.db.Exec("UPDATE broker_telemetry_batches SET history_done=false").Error; err != nil {
		t.Fatal(err)
	}
	for _, b := range [][]TelemetryData{retry, older} {
		if err := enqueuePoints(f.db, b); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 3; i++ {
		if ok, err := projectPoints(f.db, false); !ok || err != nil {
			t.Fatalf("history %v %v", ok, err)
		}
	}
	assertTelemetryCount(t, f.db, "telemetry_current_datas", "device_id=?", "sensor", 0)
	for i := 0; i < 3; i++ {
		if ok, err := projectPoints(f.db, true); !ok || err != nil {
			t.Fatalf("latest %v %v", ok, err)
		}
		assertTelemetryCount(t, f.db, "telemetry_current_datas", "number_v=? AND ts=to_timestamp(2)", 23, 1)
	}
	assertTelemetryCount(t, f.db, "telemetry_datas", "device_id=?", "sensor", 2)
}

func TestTrustedTelemetryPipelineCheckpoint(t *testing.T) {
	f := newTelemetryBrokerFixture(t)
	t.Setenv("TP_TELEMETRY_PIPELINE", "1")
	t.Setenv("TP_TELEMETRY_FANOUT", "0")
	w := telemetryBrokerWriter(f)
	w.brokerIngress = true
	var batch []*telemetryBatchItem
	for _, device := range []string{"a", "b"} {
		f.insertDevice(t, "tenant", device, "")
		f.insertBinding(t, "tenant", device, "cell", 1, "active")
		batch = append(batch, telemetryTrustedItem("tenant", device, device, uuid.NewString(), "cell", 1, 2000, "temp", 23.0))
	}
	accepted, _, _, err := w.commitTrustedTelemetry(batch)
	if err != nil || len(accepted) != 2 {
		t.Fatalf("accepted %d: %v", len(accepted), err)
	}
	if len(w.historyWake) != 1 || len(w.latestWake) != 0 {
		t.Fatal("committed batch must wake history only")
	}
	if _, _, _, err := w.commitTrustedTelemetry(batch); err != nil {
		t.Fatal(err)
	}
	assertTelemetryCount(t, f.db, "broker_telemetry_batches", "history_done=?", false, 1)
	assertTelemetryCount(t, f.db, "broker_ingress_effects", "tenant_id=? AND payload->>'receipt_values'='true' AND payload->'trigger_values' IS NULL", "tenant", 2)
	full := &telemetryEffectBudget{Count: 10000}
	if err := checkDirectSlots(f.db, batch, full); err != nil {
		t.Fatalf("replay needs no capacity: %v", err)
	}
	extra := telemetryTrustedItem("tenant", "a", "a", uuid.NewString(), "cell", 1, 3000, "temp", 24.0)
	if err := checkDirectSlots(f.db, []*telemetryBatchItem{batch[0], extra}, full); err != errEffectCapacity {
		t.Fatalf("full queue: %v", err)
	}
	assertTelemetryCount(t, f.db, "telemetry_datas", "tenant_id=?", "tenant", 0)
	if found, err := projectPoints(f.db, true); found || err != nil {
		t.Fatalf("early latest %v %v", found, err)
	}
	if found, err := projectPoints(f.db, false); !found || err != nil {
		t.Fatalf("history %v %v", found, err)
	}
	assertTelemetryCount(t, f.db, "telemetry_datas", "tenant_id=?", "tenant", 2)
	if err := f.db.Exec("ALTER TABLE telemetry_current_datas ADD CONSTRAINT fault CHECK(false)").Error; err != nil {
		t.Fatal(err)
	}
	if _, err := projectPoints(f.db, true); err == nil {
		t.Fatal("missing fault")
	}
	assertTelemetryCount(t, f.db, "broker_telemetry_batches", "history_done=?", true, 1)
	if err := f.db.Exec("ALTER TABLE telemetry_current_datas DROP CONSTRAINT fault").Error; err != nil {
		t.Fatal(err)
	}
	if found, err := projectPoints(f.db, true); !found || err != nil {
		t.Fatalf("latest %v %v", found, err)
	}
	assertTelemetryCount(t, f.db, "telemetry_current_datas", "tenant_id=?", "tenant", 2)
	assertTelemetryCount(t, f.db, "broker_telemetry_batches", "history_done=?", true, 0)
}

func TestTrustedTelemetryPackedProjection(t *testing.T) {
	f := newTelemetryBrokerFixture(t)
	one, two := 1.25, 2.5
	p := []TelemetryData{
		{TenantID: "t", DeviceID: "d", TS: 2000, Key: "a,1", NumberV: &one},
		{TenantID: "t", DeviceID: "d", TS: 2000, Key: "b", NumberV: &two},
		{TenantID: "t", DeviceID: "d", TS: 1000, Key: "b", NumberV: &one},
		{TenantID: "t", DeviceID: "e", TS: 2000, Key: "b", NumberV: &one},
	}
	if err := enqueuePoints(f.db, p); err != nil {
		t.Fatal(err)
	}
	assertTelemetryCount(t, f.db, "broker_telemetry_batches", "json_array_length(convert_from(points,'UTF8')::json)=?", 3, 1)
	for _, latest := range []bool{false, true} {
		if found, err := projectPoints(f.db, latest); !found || err != nil {
			t.Fatalf("latest %t: %v", latest, err)
		}
	}
	assertTelemetryCount(t, f.db, "telemetry_datas", "tenant_id=?", "t", 4)
	assertTelemetryCount(t, f.db, "telemetry_current_datas", "tenant_id=?", "t", 3)
	assertTelemetryCount(t, f.db, "telemetry_current_datas", "device_id='d' and key='b' and number_v=?", two, 1)
	assertTelemetryCount(t, f.db, "telemetry_current_datas", "device_id='d' and key='a,1' and number_v=?", one, 1)
}

func TestTrustedTelemetryCombinedProjection(t *testing.T) {
	f := newTelemetryBrokerFixture(t)
	w := telemetryBrokerWriter(f)
	add := func(v float64) {
		if err := enqueuePoints(f.db, []TelemetryData{{TenantID: "t", DeviceID: "d", TS: 1000, Key: "a", NumberV: &v}, {TenantID: "t", DeviceID: "d", TS: 1000, Key: "b", NumberV: &v}}); err != nil {
			t.Fatal(err)
		}
	}
	add(12)
	if err := f.db.Exec("ALTER TABLE telemetry_current_datas ADD CONSTRAINT reject_current CHECK(false)").Error; err != nil {
		t.Fatal(err)
	}
	if _, err := w.projectCombined(f.db); err == nil {
		t.Fatal("latest failure not detected")
	}
	assertTelemetryCount(t, f.db, "telemetry_datas", "tenant_id=?", "t", 0)
	assertTelemetryCount(t, f.db, "broker_telemetry_batches", "history_done=?", false, 1)
	if err := f.db.Exec("ALTER TABLE telemetry_current_datas DROP CONSTRAINT reject_current").Error; err != nil {
		t.Fatal(err)
	}
	if found, err := w.projectCombined(f.db); !found || err != nil {
		t.Fatalf("initial projection %v %v", found, err)
	}
	if len(w.latestWake) != 0 {
		t.Fatal("rollback and complete projection need no latest worker")
	}
	assertTelemetryCount(t, f.db, "broker_telemetry_batches", "history_done=?", false, 0)
	assertTelemetryCount(t, f.db, "telemetry_current_datas", "number_v=?", 12, 2)
	add(99)
	if found, err := w.projectCombined(f.db); !found || err != nil {
		t.Fatalf("retry %v %v", found, err)
	}
	if len(w.latestWake) != 1 {
		t.Fatal("conflict must wake latest after history commit")
	}
	assertTelemetryCount(t, f.db, "broker_telemetry_batches", "history_done=?", true, 1)
	if found, err := projectPoints(f.db, true); !found || err != nil {
		t.Fatalf("resolve conflict %v %v", found, err)
	}
	assertTelemetryCount(t, f.db, "telemetry_current_datas", "number_v=?", 12, 2)
}

func TestTrustedTelemetryFanout(t *testing.T) {
	f := newTelemetryBrokerFixture(t)
	t.Setenv("TP_TELEMETRY_PIPELINE", "")
	t.Setenv("TP_TELEMETRY_FANOUT", "")
	t.Setenv("GOTP_AUTOMATION_MODE", "native")
	w := telemetryBrokerWriter(f)
	w.brokerIngress = true
	var batch []*telemetryBatchItem
	for _, device := range []string{"a", "b"} {
		f.insertDevice(t, "tenant", device, "")
		f.insertBinding(t, "tenant", device, "cell", 1, "active")
		batch = append(batch, telemetryTrustedItem("tenant", device, device, uuid.NewString(), "cell", 1, 2000, "temp", 23.0))
	}
	for i := 0; i < 2; i++ {
		if _, _, _, err := w.commitTrustedTelemetry(batch); err != nil {
			t.Fatal(err)
		}
	}
	assertTelemetryCount(t, f.db, "broker_ingress_effects", "tenant_id=?", "tenant", 0)
	assertTelemetryCount(t, f.db, "broker_telemetry_fanout", "tenant_id=?", "tenant", 1)
	if e := f.db.Exec("ALTER TABLE telemetry_current_datas ADD CONSTRAINT fault CHECK(false)").Error; e != nil {
		t.Fatal(e)
	}
	if _, e := projectFanout(f.db, nil); e == nil {
		t.Fatal("expected rollback")
	}
	assertTelemetryCount(t, f.db, "telemetry_datas", "tenant_id=?", "tenant", 0)
	if e := f.db.Exec("ALTER TABLE telemetry_current_datas DROP CONSTRAINT fault").Error; e != nil {
		t.Fatal(e)
	}
	if ok, e := projectFanout(f.db, nil); !ok || e != nil {
		t.Fatal(ok, e)
	}
	assertTelemetryCount(t, f.db, "broker_telemetry_fanout", "history_at IS NOT NULL AND automation_at IS NULL AND tenant_id=?", "tenant", 1)
	assertTelemetryCount(t, f.db, "telemetry_current_datas", "number_v=?", 23, 2)
}
