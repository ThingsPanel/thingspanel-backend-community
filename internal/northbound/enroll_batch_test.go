package northbound

import (
	"context"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"testing"
)

func TestTelemetryBatchSubscriptionScope(t *testing.T) {
	old := current.Load()
	defer current.Store(old)
	Configure(Config{Enabled: true})
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err = db.Exec("CREATE TABLE northbound_source_tenants (tenant_id TEXT, active_pipelines INT)").Error; err != nil {
		t.Fatal(err)
	}
	reads := 0
	if err = db.Callback().Row().Before("gorm:row").Register("countSubscriptionReads", func(*gorm.DB) { reads++ }); err != nil {
		t.Fatal(err)
	}
	for _, want := range []int{2, 4} {
		err = db.Transaction(func(tx *gorm.DB) error {
			enroll := TelemetryBatch(context.Background(), tx)
			for _, tenant := range []string{"a", "a", "b", "a"} {
				if err := enroll(TelemetryInput{TenantID: tenant, DeviceID: "device", ReceiptID: "receipt", Values: map[string]any{"v": 1}}); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if reads != want {
			t.Fatalf("subscription reads = %d; want %d", reads, want)
		}
	}
}
