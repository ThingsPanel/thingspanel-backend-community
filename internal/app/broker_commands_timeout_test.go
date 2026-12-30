package app

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/sirupsen/logrus"
	"github.com/spf13/viper"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"project/internal/brokercommands"
)

func TestBrokerCommandWorkerUsesConfiguredDeviceAcknowledgementTimeout(t *testing.T) {
	db, id := seedAcknowledgedTimeoutCommand(t)

	old := viper.Get("mqtt.command_ack_timeout")
	viper.Set("mqtt.command_ack_timeout", 0)
	if got := brokercommands.DeviceAcknowledgementTimeout(); got != 30*time.Second {
		t.Fatalf("default command acknowledgement timeout=%s, want 30s", got)
	}
	viper.Set("mqtt.command_ack_timeout", "10s")
	t.Cleanup(func() { viper.Set("mqtt.command_ack_timeout", old) })
	worker := &brokerCommandWorker{store: brokercommands.New(db)}
	if err := worker.sweepStaleDispatches(context.Background()); err != nil {
		t.Fatal(err)
	}
	var got brokercommands.Row
	if err := db.Take(&got, "id=?", id).Error; err != nil || got.State != brokercommands.StateFailed {
		t.Fatalf("worker sweep state=%q err=%v", got.State, err)
	}
	var log struct{ Status, ErrorMessage string }
	if err := db.Table("command_set_logs").Select("status,error_message").Where("message_id=?", id).Scan(&log).Error; err != nil || log.Status != "2" {
		t.Fatalf("worker sweep log status=%q error=%q err=%v", log.Status, log.ErrorMessage, err)
	}
}

func TestBrokerCommandWorkerSweepsTimeoutWhileRuntimeSyncFails(t *testing.T) {
	db, id := seedAcknowledgedTimeoutCommand(t)
	old := viper.Get("mqtt.command_ack_timeout")
	viper.Set("mqtt.command_ack_timeout", "10s")
	t.Cleanup(func() { viper.Set("mqtt.command_ack_timeout", old) })
	done := make(chan struct{})
	worker := &brokerCommandWorker{store: brokercommands.New(db), logger: logrus.New(), done: done, runtimeSync: func(context.Context) error { return gorm.ErrInvalidDB }}
	ctx, cancel := context.WithCancel(context.Background())
	go worker.run(ctx)

	deadline := time.After(2 * time.Second)
	for {
		var got brokercommands.Row
		if err := db.Take(&got, "id=?", id).Error; err != nil {
			t.Fatal(err)
		}
		if got.State == brokercommands.StateFailed {
			break
		}
		select {
		case <-deadline:
			cancel()
			<-done
			t.Fatalf("runtime sync failure prevented timeout sweep; state=%q", got.State)
		case <-time.After(10 * time.Millisecond):
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("worker did not stop after cancellation")
	}
}

func seedAcknowledgedTimeoutCommand(t *testing.T) (*gorm.DB, string) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(t.TempDir()+"/worker.db"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := db.AutoMigrate(&brokercommands.Row{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`CREATE TABLE command_set_logs (id text PRIMARY KEY, device_id text, message_id text, status text, error_message text)`).Error; err != nil {
		t.Fatal(err)
	}
	id := uuid.NewString()
	now := time.Now().UTC()
	row := brokercommands.Row{ID: id, TenantID: "tenant", CallerID: "caller", Intent: "device.command", IdempotencyKey: "key", DeviceID: "device", TargetDeviceID: "device", RouteCell: "cell", RouteEpoch: 1, ExpiresAt: now.Add(time.Hour), State: brokercommands.StateBrokerAccepted, CreatedAt: now.Add(-time.Minute), UpdatedAt: now.Add(-20 * time.Second)}
	if err := db.Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO command_set_logs (id,device_id,message_id,status) VALUES (?,?,?,?)`, id, row.DeviceID, id, "1").Error; err != nil {
		t.Fatal(err)
	}
	return db, id
}
