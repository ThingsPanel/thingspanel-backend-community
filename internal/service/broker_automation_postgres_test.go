package service

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"project/internal/model"
)

func automationPG(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("TEST_BROKER_DATABASE_DSN")
	if dsn == "" {
		t.Skip("set TEST_BROKER_DATABASE_DSN to an isolated PostgreSQL test database")
	}
	admin, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("open isolated PostgreSQL: %v", err)
	}
	adminSQL, err := admin.DB()
	if err != nil {
		t.Fatal(err)
	}
	schema := "broker_auto_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	quoted := `"` + schema + `"`
	if err := admin.Exec("CREATE SCHEMA " + quoted).Error; err != nil {
		t.Fatal(err)
	}
	scopedDSN := automationDSNWithSchema(dsn, schema)
	db, err := gorm.Open(postgres.Open(scopedDSN), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	dbSQL, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	dbSQL.SetMaxOpenConns(32)
	t.Cleanup(func() {
		_ = dbSQL.Close()
		_ = admin.Exec("DROP SCHEMA " + quoted + " CASCADE").Error
		_ = adminSQL.Close()
	})
	models := []interface{}{
		&model.Device{}, &model.SceneAutomation{}, &model.DeviceTriggerCondition{},
		&model.SceneActionInfo{}, &model.CommandSetLog{},
	}
	if err := db.AutoMigrate(models...); err != nil {
		t.Fatalf("create community tables: %v", err)
	}
	if err := db.Exec(`CREATE TABLE broker_transport_bindings (
		tenant_id varchar(256) NOT NULL, device_id varchar(256) NOT NULL,
		broker_cell varchar(128) NOT NULL, route_epoch bigint NOT NULL,
		phase varchar(24) NOT NULL, PRIMARY KEY(tenant_id,device_id))`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`CREATE TABLE broker_ingress_receipts (
		id uuid PRIMARY KEY, tenant_id varchar(36) NOT NULL, device_id varchar(36) NOT NULL,
		stream varchar(64) NOT NULL, source_event_id varchar(256), broker_cell varchar(128) NOT NULL,
		route_epoch bigint NOT NULL, payload bytea NOT NULL DEFAULT '', metadata jsonb NOT NULL DEFAULT '{}'::jsonb,
		canonical_sha256 bytea NOT NULL DEFAULT decode(repeat('00',32),'hex'), state varchar(16) NOT NULL DEFAULT 'processed',
		attempts integer NOT NULL DEFAULT 0, retry_after timestamptz NOT NULL DEFAULT now(),
		last_error varchar(512) NOT NULL DEFAULT '', created_at timestamptz NOT NULL DEFAULT now(), processed_at timestamptz)`).Error; err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"005_ingress_effects.sql", "006_commands.sql", "009_automation_actions.sql", "026_telemetry_fanout.sql"} {
		b, err := os.ReadFile(filepath.Join("..", "..", "sql", "broker", file))
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Exec(strings.ReplaceAll(string(b), "public.", "")).Error; err != nil {
			t.Fatalf("apply %s: %v", file, err)
		}
	}
	installServiceCommandIdentityFixture(t, db)
	return db
}

func automationDSNWithSchema(dsn, schema string) string {
	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		u, err := url.Parse(dsn)
		if err == nil {
			q := u.Query()
			q.Set("search_path", schema)
			u.RawQuery = q.Encode()
			return u.String()
		}
	}
	return dsn + " search_path=" + schema
}

type automationFixture struct {
	tenant, device, scene, receipt, effect string
	cell                                   string
	epoch                                  uint64
}

func seedAutomationFixture(t *testing.T, db *gorm.DB) automationFixture {
	t.Helper()
	f := automationFixture{tenant: uuid.NewString(), device: uuid.NewString(), scene: uuid.NewString(), receipt: uuid.NewString(), effect: uuid.NewString(), cell: "cell-a", epoch: 7}
	device := model.Device{ID: f.device, TenantID: f.tenant, Voucher: "{}", IsEnabled: "enabled", ActivateFlag: "active", DeviceNumber: "device-number", IsOnline: 1}
	if err := db.Create(&device).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO broker_transport_bindings(tenant_id,device_id,broker_cell,route_epoch,phase) VALUES(?,?,?,?,?)", f.tenant, f.device, f.cell, f.epoch, "active").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO broker_ingress_receipts(id,tenant_id,device_id,stream,broker_cell,route_epoch,payload) VALUES(?,?,?,'event',?,?,?)", f.receipt, f.tenant, f.device, f.cell, f.epoch, []byte(`{}`)).Error; err != nil {
		t.Fatal(err)
	}
	trigger, err := json.Marshal(automationTrigger{Type: model.TRIGGER_PARAM_TYPE_TEL, Values: map[string]interface{}{"temperature": float64(24)}, Cell: f.cell, Epoch: f.epoch})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO broker_ingress_effects(id,receipt_id,tenant_id,device_id,effect_kind,payload,state) VALUES(?,?,?,?,'automation',?::jsonb,'pending')", f.effect, f.receipt, f.tenant, f.device, string(trigger)).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.SceneAutomation{ID: f.scene, Name: "test", Enabled: "Y", TenantID: f.tenant, Creator: "test", Updator: "test", CreatedAt: time.Now().UTC()}).Error; err != nil {
		t.Fatal(err)
	}
	paramType, param, operator := "TEL", "temperature", ">"
	condition := model.DeviceTriggerCondition{ID: uuid.NewString(), SceneAutomationID: f.scene, Enabled: "Y", GroupID: "g1", TriggerConditionType: model.DEVICE_TRIGGER_CONDITION_TYPE_ONE, TriggerSource: &f.device, TriggerParamType: &paramType, TriggerParam: &param, TriggerOperator: &operator, TriggerValue: "20", TenantID: f.tenant}
	if err := db.Create(&condition).Error; err != nil {
		t.Fatal(err)
	}
	actionParamType, actionParam, actionValue := "CMD", "switch", `{"method":"switch","params":{"on":true}}`
	action := model.SceneActionInfo{ID: uuid.NewString(), SceneID: f.scene, ActionTarget: f.device, ActionType: model.AUTOMATE_ACTION_TYPE_ONE, ActionParamType: &actionParamType, ActionParam: &actionParam, ActionValue: &actionValue, CreatedAt: time.Now().UTC(), TenantID: f.tenant}
	if err := db.Create(&action).Error; err != nil {
		t.Fatal(err)
	}
	return f
}

func installServiceCommandIdentityFixture(t *testing.T, db *gorm.DB) {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("..", "brokercommands", "testdata", "identity-fixture.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(string(body)).Error; err != nil {
		t.Fatal(err)
	}
}
