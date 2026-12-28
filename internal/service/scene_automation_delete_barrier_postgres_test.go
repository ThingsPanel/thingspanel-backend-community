package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
	"project/internal/model"
	"project/internal/query"
	"project/pkg/errcode"
	"project/pkg/global"
)

func setupSceneDeleteBarrierDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := brokerEvidenceTestDB(t)
	models := []interface{}{
		&model.SceneAutomation{}, &model.DeviceTriggerCondition{}, &model.OneTimeTask{}, &model.PeriodicTask{}, &model.ActionInfo{},
		&model.DeviceTriggerCondition{}, &model.TelemetryCurrentData{}, &model.TelemetryData{}, &model.TelemetrySetLog{},
		&model.AttributeData{}, &model.AttributeSetLog{}, &model.EventData{}, &model.CommandSetLog{},
	}
	if err := db.AutoMigrate(models...); err != nil {
		t.Fatalf("migrate isolated scene/delete fixture: %v", err)
	}
	return db
}

func useSceneDeleteBarrierDB(t *testing.T, db *gorm.DB) {
	t.Helper()
	redisAddr := os.Getenv("TEST_DEVICE_DELETE_REDIS_ADDR")
	if redisAddr == "" {
		t.Skip("isolated Redis address not configured")
	}
	oldDB, oldRedis, oldQ := global.DB, global.REDIS, *query.Q
	global.DB = db
	query.SetDefault(db)
	global.REDIS = redis.NewClient(&redis.Options{Addr: redisAddr, MaxRetries: 0})
	t.Cleanup(func() {
		_ = global.REDIS.Close()
		global.DB, global.REDIS, *query.Q = oldDB, oldRedis, oldQ
	})
}

func sceneDeleteFixtureDevice(t *testing.T, db *gorm.DB, tenant, id string) {
	t.Helper()
	row := model.Device{ID: id, TenantID: tenant, DeviceNumber: "number-" + id, Voucher: "voucher-" + id, IsEnabled: "enabled", ActivateFlag: "active"}
	if err := db.Create(&row).Error; err != nil {
		t.Fatalf("create device %q: %v", id, err)
	}
}

func assertSceneErrorCode(t *testing.T, err error, want int) {
	t.Helper()
	var got *errcode.Error
	if !errors.As(err, &got) || got.Code != want {
		t.Fatalf("error=%v, want code %d", err, want)
	}
}

func nextSceneDeleteAdvisoryKey() int64 { return time.Now().UnixNano() }

type sceneDeleteGate struct {
	conn *sql.Conn
	key  int64
}

func installSceneDeleteAdvisoryGate(t *testing.T, db *gorm.DB, table, timing, triggerName, functionName string, key int64) *sceneDeleteGate {
	t.Helper()
	conn, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	lockedConn, err := conn.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lockedConn.ExecContext(context.Background(), "SELECT pg_advisory_lock($1)", key); err != nil {
		_ = lockedConn.Close()
		t.Fatalf("lock advisory barrier: %v", err)
	}
	if err := db.Exec(fmt.Sprintf(`CREATE OR REPLACE FUNCTION %s() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN PERFORM pg_advisory_lock(%d); IF TG_OP='DELETE' THEN RETURN OLD; ELSE RETURN NEW; END IF; END $$`, functionName, key)).Error; err != nil {
		_, _ = lockedConn.ExecContext(context.Background(), "SELECT pg_advisory_unlock($1)", key)
		_ = lockedConn.Close()
		t.Fatalf("create barrier function: %v", err)
	}
	if err := db.Exec(fmt.Sprintf("DROP TRIGGER IF EXISTS %s ON %s", triggerName, table)).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(fmt.Sprintf("CREATE TRIGGER %s %s ON %s FOR EACH ROW EXECUTE FUNCTION %s()", triggerName, timing, table, functionName)).Error; err != nil {
		t.Fatal(err)
	}
	gate := &sceneDeleteGate{conn: lockedConn, key: key}
	t.Cleanup(func() { gate.release(t) })
	return gate
}

func (g *sceneDeleteGate) release(t *testing.T) {
	t.Helper()
	if g.conn == nil {
		return
	}
	if _, err := g.conn.ExecContext(context.Background(), "SELECT pg_advisory_unlock($1)", g.key); err != nil {
		t.Errorf("release advisory barrier: %v", err)
	}
	if err := g.conn.Close(); err != nil {
		t.Errorf("close advisory barrier connection: %v", err)
	}
	g.conn = nil
}

func waitForSceneDeleteGate(t *testing.T, db *gorm.DB, queryFragment string) int {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		var pid int
		if err := db.Raw(`SELECT pid FROM pg_stat_activity WHERE wait_event='advisory' AND query ILIKE ? ORDER BY query_start DESC LIMIT 1`, "%"+queryFragment+"%").Scan(&pid).Error; err != nil {
			t.Fatal(err)
		}
		if pid != 0 {
			return pid
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("operation did not reach advisory gate for %q", queryFragment)
	return 0
}

func waitForSceneDeviceLockWait(t *testing.T, db *gorm.DB, blockerPID int) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		var found bool
		if err := db.Raw(`SELECT EXISTS(SELECT 1 FROM pg_stat_activity a WHERE a.wait_event_type='Lock' AND ? = ANY(pg_blocking_pids(a.pid)))`, blockerPID).Scan(&found).Error; err != nil {
			t.Fatal(err)
		}
		if found {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("competing operation did not wait on a device row lock")
}
