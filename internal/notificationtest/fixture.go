// Package notificationtest isolates member and device tests in a disposable PostgreSQL schema.
package notificationtest

import (
	"net/url"
	"os"
	"strings"
	"testing"

	"project/internal/query"
	"project/pkg/global"

	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const approvedDSN = "postgres://notification_test:fixture-only-password@127.0.0.1:25543/notification_test"

func Open(t *testing.T) {
	t.Helper()
	dsn := os.Getenv("NOTIFICATION_TEST_DSN")
	if dsn == "" {
		t.Skip("NOTIFICATION_TEST_DSN fixture not supplied")
	}
	if dsn != approvedDSN {
		t.Fatal("refusing non-approved notification fixture DSN")
	}
	adminDB, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatal("could not open approved notification fixture")
	}
	var database, user string
	if err := adminDB.Raw(`SELECT current_database(), current_user`).Row().Scan(&database, &user); err != nil || database != "notification_test" || user != "notification_test" {
		t.Fatal("fixture connection did not match approved database identity")
	}
	schema := "notification_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if err := adminDB.Exec(`CREATE SCHEMA "` + schema + `"`).Error; err != nil {
		t.Fatal("could not create isolated fixture schema")
	}
	adminPool, err := adminDB.DB()
	if err != nil {
		t.Fatal("could not access approved fixture pool")
	}
	_ = adminPool.Close()
	parsed, err := url.Parse(dsn)
	if err != nil {
		t.Fatal("could not parse approved fixture DSN")
	}
	queryValues := parsed.Query()
	queryValues.Set("options", "-c search_path="+schema)
	parsed.RawQuery = queryValues.Encode()
	db, err := gorm.Open(postgres.Open(parsed.String()), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatal("could not open isolated fixture schema")
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal("could not access isolated fixture pool")
	}
	pool.SetMaxOpenConns(4)
	previousDB := global.DB
	global.DB = db
	query.SetDefault(db)
	t.Cleanup(func() {
		global.DB = previousDB
		if previousDB != nil {
			query.SetDefault(previousDB)
		}
		_ = pool.Close()
		cleanup, cleanupErr := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Discard})
		if cleanupErr == nil {
			_ = cleanup.Exec(`DROP SCHEMA "` + schema + `" CASCADE`).Error
			if cleanupPool, poolErr := cleanup.DB(); poolErr == nil {
				_ = cleanupPool.Close()
			}
		}
	})
}
