package service

import (
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"project/internal/model"
	"project/internal/query"
	"testing"
)

func TestOTADispatchSelection(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetMaxOpenConns(1)
	for _, stmt := range []string{
		"CREATE TABLE devices (id TEXT PRIMARY KEY, tenant_id TEXT)",
		"INSERT INTO devices VALUES ('d','a'),('foreign','b')",
		"CREATE TABLE ota_upgrade_tasks (id TEXT PRIMARY KEY, ota_upgrade_package_id TEXT)",
		"INSERT INTO ota_upgrade_tasks VALUES ('task','pkg')",
		"CREATE TABLE ota_upgrade_packages (id TEXT PRIMARY KEY, tenant_id TEXT)",
		"INSERT INTO ota_upgrade_packages VALUES ('pkg','a'),('task','a'),('other','b')",
		"CREATE TABLE ota_upgrade_task_details (id TEXT PRIMARY KEY, device_id TEXT, status INT)",
		"INSERT INTO ota_upgrade_task_details VALUES ('self','d',1),('done','d',4),('unrelated','foreign',2)",
	} {
		if err := db.Exec(stmt).Error; err != nil {
			t.Fatal(err)
		}
	}
	q := query.Use(db)
	if err := checkOTATargets(q, "a", "pkg", []string{"d"}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		pkg string
		ids []string
	}{{"other", []string{"d"}}, {"pkg", []string{"d", "foreign"}}, {"pkg", []string{"d", "d"}}, {"pkg", nil}} {
		if checkOTATargets(q, "a", c.pkg, c.ids) == nil {
			t.Fatalf("invalid targets accepted: %v", c)
		}
	}
	pkg, err := otaPackageForTask(q, "task", "a")
	if err != nil || pkg.ID != "pkg" {
		t.Fatalf("package=%v err=%v", pkg, err)
	}
	if _, err := otaPackageForTask(q, "task", "b"); err == nil {
		t.Fatal("accepted another tenant's package")
	}
	detail := &model.OtaUpgradeTaskDetail{ID: "self", DeviceID: "d"}
	if n, err := otherOTATasks(q, detail); err != nil || n != 0 {
		t.Fatalf("current task blocked itself: %d %v", n, err)
	}
	if err := db.Exec("INSERT INTO ota_upgrade_task_details VALUES ('running','d',3)").Error; err != nil {
		t.Fatal(err)
	}
	if n, err := otherOTATasks(q, detail); err != nil || n != 1 {
		t.Fatalf("missed ongoing task: %d %v", n, err)
	}
}
