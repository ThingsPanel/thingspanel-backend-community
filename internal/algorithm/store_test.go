package algorithm

import (
	"errors"
	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"os"
	"testing"
)

func TestAlgorithmLifecycle(t *testing.T) {
	dsn := os.Getenv("TEST_ALGORITHM_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set TEST_ALGORITHM_POSTGRES_DSN for isolated algorithm tests")
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := gorm.Open(postgres.Open(dsn))
	must(err)
	sqlDB, err := db.DB()
	must(err)
	defer sqlDB.Close()
	tx := db.Begin()
	must(tx.Error)
	defer tx.Rollback()
	schema := "alg_" + uuid.New().String()[:8]
	must(tx.Exec("CREATE SCHEMA " + schema).Error)
	must(tx.Exec("SET LOCAL search_path TO " + schema).Error)
	must(tx.Exec("CREATE TABLE devices(id text, tenant_id text,device_config_id text)").Error)
	must(tx.Exec("CREATE TABLE device_configs(id text,tenant_id text)").Error)
	must(tx.Exec("INSERT INTO devices VALUES ('d1','t','tpl'),('d2','t','tpl'),('other','x','tpl')").Error)
	must(tx.Exec("INSERT INTO device_configs VALUES ('tpl','t')").Error)
	must(Initialize(tx))
	defer initialized.Store(nil)
	b := Binding{TenantID: "t", Scope: "template", ScopeID: "tpl", AlgorithmID: "moving-average", InputKey: "x", OutputKey: "algo_mean", Window: 3, Enabled: true}
	if !errors.Is(Save(tx, b, false), ErrMissing) {
		t.Fatal("save before install")
	}
	if !errors.Is(Install(tx, "t", "predictive-maintenance", false), ErrBinding) {
		t.Fatal("enterprise installed")
	}
	must(Install(tx, "t", b.AlgorithmID, false))
	must(Install(tx, "t", b.AlgorithmID, false))
	must(Save(tx, b, false))
	if !errors.Is(Install(tx, "t", b.AlgorithmID, true), ErrInUse) {
		t.Fatal("removed in-use install")
	}
	if _, err := List(tx, "t", "device", "other"); !errors.Is(err, ErrScope) {
		t.Fatal("tenant leak")
	}
	read := func(device string) Binding {
		rows, err := List(tx, "t", "device", device)
		must(err)
		if len(rows) != 1 {
			t.Fatalf("bindings %+v", rows)
		}
		return rows[0]
	}
	if !read("d1").Inherited {
		t.Fatal("no inheritance")
	}
	process := func(device string, x any) map[string]float64 {
		out, err := Process(tx, "t", device, map[string]any{"x": x})
		must(err)
		return out
	}
	if len(process("d1", 1.0))+len(process("d2", 80.0))+len(process("d1", 2.0)) != 0 {
		t.Fatal("mixed samples")
	}
	if out := process("d1", 3.0); out["algo_mean"] != 2 {
		t.Fatalf("mean %+v", out)
	}
	b.Scope = "device"
	b.ScopeID = "d1"
	b.Enabled = false
	must(Save(tx, b, false))
	if row := read("d1"); row.Inherited || !row.HasTemplate || row.Enabled {
		t.Fatal("override failed")
	}
	if len(process("d1", 88.0)) > 0 {
		t.Fatal("disabled")
	}
	must(Save(tx, b, true))
	if !read("d1").Inherited {
		t.Fatal("restore failed")
	}
	for i := 0; i < 53; i++ {
		process("d1", "bad")
	}
	logs, err := Logs(tx, "t", "d1")
	must(err)
	var count int64
	must(tx.Model(&Run{}).Count(&count).Error)
	if count != 50 || len(logs) != 50 || logs[0].Error == "" {
		t.Fatal("log retention", count)
	}
	b.Scope = "template"
	b.ScopeID = "tpl"
	must(Save(tx, b, true))
	must(Install(tx, "t", b.AlgorithmID, true))
}

// Exercise all bundled algorithms together. Installation alone must not
// collect values until a template or device actually references the algorithm.
func TestFreeAlgorithms(t *testing.T) {
	dsn := os.Getenv("TEST_ALGORITHM_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set TEST_ALGORITHM_POSTGRES_DSN")
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := gorm.Open(postgres.Open(dsn))
	must(err)
	sqlDB, err := db.DB()
	must(err)
	defer sqlDB.Close()
	tx := db.Begin()
	must(tx.Error)
	defer tx.Rollback()
	schema := "alg_" + uuid.NewString()[:8]
	must(tx.Exec("CREATE SCHEMA " + schema).Error)
	must(tx.Exec("SET LOCAL search_path TO " + schema).Error)
	must(tx.Exec("CREATE TABLE devices(id text, tenant_id text,device_config_id text)").Error)
	must(tx.Exec("CREATE TABLE device_configs(id text,tenant_id text)").Error)
	must(tx.Exec("INSERT INTO devices VALUES ('d','t','tpl')").Error)
	must(tx.Exec("INSERT INTO device_configs VALUES ('tpl','t')").Error)
	must(Initialize(tx))
	defer initialized.Store(nil)
	want := map[string]float64{"moving-average": 12, "trend": 16, "anomaly": 0}
	if os.Getenv("TP_SKTIME_SOCKET") != "" {
		want["sktime-drift"] = 16
	}
	for id := range want {
		must(Install(tx, "t", id, false))
		must(Install(tx, "t", id, false))
	}
	process := func(x float64) map[string]float64 {
		out, err := Process(tx, "t", "d", map[string]any{"x": x})
		must(err)
		return out
	}
	if len(process(90)) != 0 {
		t.Fatal("unexpected output before binding")
	}
	for id := range want {
		must(Save(tx, Binding{TenantID: "t", Scope: "template", ScopeID: "tpl", AlgorithmID: id, InputKey: "x", OutputKey: "algo_" + id, Window: 3, Enabled: true}, false))
	}
	if len(process(10))+len(process(12)) != 0 {
		t.Fatal("premature output")
	}
	results := process(14)
	for id, v := range want {
		if got, ok := results["algo_"+id]; !ok || got != v {
			t.Errorf("%s: want %v, got %v", id, v, results)
		}
	}
}
