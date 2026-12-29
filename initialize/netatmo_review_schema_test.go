package initialize

import (
	"os"
	"strings"
	"sync"
	"testing"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestNetatmoReviewSchemaPostgres(t *testing.T) {
	dsn := os.Getenv("TP_NETATMO_SCHEMA_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("isolated fixture required")
	}
	if !strings.Contains(dsn, "host=127.0.0.1") || !strings.Contains(dsn, "dbname=netatmo_schema_fixture") {
		t.Fatal("isolated fixture required")
	}
	db, e := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Discard})
	if e != nil {
		t.Fatal(e)
	}
	pool, e := db.DB()
	if e != nil {
		t.Fatal(e)
	}
	defer pool.Close()
	var empty bool
	if e = db.Raw("SELECT NOT EXISTS(SELECT 1 FROM pg_tables WHERE schemaname='public')").Scan(&empty).Error; e != nil || !empty {
		t.Fatal("fresh DB required")
	}
	for _, f := range []string{"official_service_access_prefix.sql", "official_netatmo_devices.sql"} {
		b, e := os.ReadFile("../internal/servicecredential/testdata/" + f)
		if e != nil {
			t.Fatal(e)
		}
		if e = db.Exec(string(b)).Error; e != nil {
			t.Fatal(e)
		}
	}
	errs := make(chan error, 6)
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); errs <- ApplyNetatmoReviewSchema(db) }()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		if e != nil {
			t.Fatal(e)
		}
	}
	var count int64
	if e = db.Table(componentMigrationLedgerTable).Where("module_name=?", netatmoReviewMigrationModule).Count(&count).Error; e != nil || count != 1 {
		t.Fatal("migration ledger", e, count)
	}
	if e = ApplyNetatmoReviewSchema(db); e != nil {
		t.Fatal("restart", e)
	}
	if e = db.Exec("ALTER TABLE service_access_netatmo_binding DROP CONSTRAINT netatmo_binding_consent_fk").Error; e != nil {
		t.Fatal(e)
	}
	if e = ApplyNetatmoReviewSchema(db); e == nil {
		t.Fatal("missing scope FK accepted")
	}
	t.Log("PASS opt-in schema with actual component runner: six concurrent startups, one ledger receipt, restart idempotent, missing consent FK denied")
}
