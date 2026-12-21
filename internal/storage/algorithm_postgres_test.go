package storage

import (
	"github.com/google/uuid"
	"os"
	"project/internal/algorithm"
	"testing"
	"time"
)

func TestAlgorithmTrustedTelemetry(t *testing.T) {
	if os.Getenv("TP_TELEMETRY_BROKER_TEST_DSN") == "" {
		t.Skip("set TP_TELEMETRY_BROKER_TEST_DSN")
	}
	f := newTelemetryBrokerFixture(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(f.db.Exec("ALTER TABLE devices ADD COLUMN IF NOT EXISTS device_config_id varchar(36)").Error)
	must(algorithm.Initialize(f.db))
	const tenant, device = "tenant-a", "device-a"
	f.insertDevice(t, tenant, device, "")
	f.insertBinding(t, tenant, device, "cell", 1, "active")
	must(algorithm.Install(f.db, tenant, "moving-average", false))
	must(algorithm.Save(f.db, algorithm.Binding{TenantID: tenant, Scope: "device", ScopeID: device, AlgorithmID: "moving-average", InputKey: "temp", OutputKey: "algo_mean", Window: 3, Enabled: true}, false))
	w := telemetryBrokerWriter(f)
	timestamp := time.Now().Add(-time.Second).UnixMilli()
	for i := 1; i <= 3; i++ {
		item := telemetryTrustedItem(tenant, device, device, uuid.NewString(), "cell", 1, timestamp+int64(i), "temp", float64(i))
		for retry := 0; retry < 2; retry++ {
			_, _, _, err := w.commitTrustedTelemetry([]*telemetryBatchItem{item})
			must(err)
		}
	}
	assertTelemetryCount(t, f.db, "algorithm_runs", "device_id=?", device, 1)
	assertTelemetryCount(t, f.db, "telemetry_datas", "device_id=? AND key='algo_mean' AND number_v=2", device, 1)
	assertTelemetryCount(t, f.db, "telemetry_current_datas", "device_id=? AND key='algo_mean' AND number_v=2", device, 1)
	assertTelemetryCount(t, f.db, "broker_ingress_effects", "device_id=? AND payload->'trigger_values'->>'algo_mean'='2'", device, 1)
}
