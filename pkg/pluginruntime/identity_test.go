package pluginruntime

import (
	"context"
	"testing"
	"time"

	"project/internal/pluginidentity"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func TestPluginRuntimeRequiresLiveSharedInstallation(t *testing.T) {
	for _, pair := range [][2]string{{"modbus", "MODBUS"}, {"http-adapter", "HTTP"}} {
		t.Run(pair[0], func(t *testing.T) { checkPluginInstallation(t, pair[0], pair[1]) })
	}
}

func checkPluginInstallation(t *testing.T, plugin, service string) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	pool.SetMaxOpenConns(1)
	defer pool.Close()
	if err := db.AutoMigrate(&pluginidentity.Record{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("CREATE TABLE plugin_installations (tenant_id text, plugin_id text, generation integer, desired text, state text)").Error; err != nil {
		t.Fatal(err)
	}
	owner := pluginidentity.NewStore(func() *gorm.DB { return db })
	now := time.Now().UTC()
	issue := func(tenant, plugin, service string, generation int64, ttl time.Duration) string {
		t.Helper()
		token, _, err := owner.Issue(tenant, plugin, service, generation, ttl, now)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	check := func(token string, allowed bool) {
		t.Helper()
		got, err := Authenticate(context.Background(), db, token)
		if allowed {
			if err != nil || got == nil || got.TenantID != "" {
				t.Fatalf("valid shared identity rejected: %v", err)
			}
		} else if !Denied(err) || got != nil {
			t.Fatalf("expected denied identity, got %v", err)
		}
	}
	install := func(tenant, plugin string, generation int64, desired, state string) {
		t.Helper()
		if err := db.Exec("DELETE FROM plugin_installations WHERE plugin_id=?", plugin).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Exec("INSERT INTO plugin_installations VALUES(?,?,?,?,?)", tenant, plugin, generation, desired, state).Error; err != nil {
			t.Fatal(err)
		}
	}
	check("", false)
	check("malformed", false)
	valid := issue("", plugin, service, 1, time.Minute)
	check(valid, false)
	install("tenant", plugin, 1, "enabled", "enabled")
	check(valid, false)
	install("", plugin, 1, "enabled", "enabled")
	check(valid, true)
	check(issue("tenant", plugin, service, 1, time.Minute), false)
	install("", plugin, 1, "disabled", "enabled")
	check(valid, false)
	install("", plugin, 1, "enabled", "installing")
	check(valid, false)
	install("", plugin, 2, "enabled", "enabled")
	check(valid, false)
	current := issue("", plugin, service, 2, time.Minute)
	check(current, true)
	check(valid, false)
	if count, err := owner.Revoke("", plugin, now); err != nil || count != 1 {
		t.Fatalf("revoke: %d, %v", count, err)
	}
	check(current, false)
	install("", plugin, 3, "enabled", "enabled")
	check(issue("", plugin, service, 3, -time.Second), false)
	install("", plugin, 4, "enabled", "enabled")
	other := map[string]string{"HTTP": "MODBUS", "MODBUS": "HTTP"}[service]
	check(issue("", plugin, other, 4, time.Minute), false)
}
