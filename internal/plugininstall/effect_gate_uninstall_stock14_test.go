package plugininstall

import "testing"

// Only a guarded isolated fixture with staged DDL already registered.
func TestBoundUninstallStock14Registered(t *testing.T) {
	db := selectionPGOpen(t)
	var version, extension string
	if err := db.Raw("SHOW server_version").Scan(&version).Error; err != nil || version != "14.5" {
		t.Fatal("stock PG14 required")
	}
	if err := db.Raw("SELECT extversion FROM pg_extension WHERE extname='timescaledb'").Scan(&extension).Error; err != nil || extension != "2.8.1" {
		t.Fatal("stock Timescale required")
	}
	const id = "00000000-0000-4000-8000-000000000001"
	var before, after string
	if err := db.Raw("SELECT md5(row_to_json(i)::text) FROM plugin_installations i WHERE id=?", id).Scan(&before).Error; err != nil || len(before) != 32 {
		t.Fatal("old fixture row absent")
	}
	boundUninstallScenarios(t, db)
	conn, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	if err = conn.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := selectionPGOpen(t)
	requireBoundUninstallRestart(t, reopened)
	if err = reopened.Raw("SELECT md5(row_to_json(i)::text) FROM plugin_installations i WHERE id=?", id).Scan(&after).Error; err != nil || before != after {
		t.Fatal("old fixture row changed")
	}
	t.Log("PASS stock14 actual bound operation reservation/dispatch checks and old row preservation; no effects")
}
