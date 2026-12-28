package dal

import (
	"os"
	"testing"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"project/internal/model"
)

func TestControlGuard(t *testing.T) {
	raw := `{"controlBindings":{"items":[]}}`
	if (&model.Device{ProtocolConfig: &raw}).BeforeCreate(nil) == nil {
		t.Fatal("reserved member accepted on ordinary creation")
	}
	if protectDeviceControls(map[string]any{"protocol_config": &raw}) == nil {
		t.Fatal("reserved member accepted on ordinary update")
	}
	dsn := os.Getenv("TP_CONTROL_TEST_DSN")
	if dsn == "" {
		t.Skip("isolated PostgreSQL not configured")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sql, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer sql.Close()
	sql.SetMaxOpenConns(1)
	if err = db.Exec(`CREATE TEMP TABLE devices(id text,device_config_id text,protocol_config json);
 INSERT INTO devices VALUES('d','c','{"controlBindings":{"nonce":"protected"}}')`).Error; err != nil {
		t.Fatal(err)
	}
	options := `{"port":1}`
	for index, config := range []string{"c", "c2", "c"} {
		changes := map[string]any{"device_config_id": &config}
		if config == "c" {
			changes["protocol_config"] = &options
		}
		if err = protectDeviceControls(changes); err != nil {
			t.Fatal(err)
		}
		if err = db.Table("devices").Where("id='d'").Updates(changes).Error; err != nil {
			t.Fatal(err)
		}
		var result struct {
			Port  int
			Nonce string
		}
		if err = db.Raw(`SELECT (protocol_config->>'port')::int AS port, coalesce(protocol_config->'controlBindings'->>'nonce','') AS nonce FROM devices`).Scan(&result).Error; err != nil {
			t.Fatal(err)
		}
		if result.Port != 1 || (result.Nonce != "protected" && result.Nonce != "") {
			t.Fatal("incorrect protected option merge")
		}
		if (index == 0) != (result.Nonce == "protected") {
			t.Fatal("binding survived configuration change")
		}
	}
}
