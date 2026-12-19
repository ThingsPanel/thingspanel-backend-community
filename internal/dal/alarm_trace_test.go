package dal

import (
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"os"
	"project/pkg/global"
	"testing"
)

func TestAlarmTraceTenantScope(t *testing.T) {
	if os.Getenv("TRACE_LOCAL_PG") != "1" {
		t.Skip("requires local PostgreSQL Unix socket")
	}
	db, err := gorm.Open(postgres.Open("host=/tmp dbname=postgres sslmode=disable"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	for _, stmt := range []string{`SET search_path=pg_temp`, `CREATE TEMP TABLE notification_source_outbox(tenant_id text,source_deployment_id text,source_event_id text,source_action_id text,notification_group_id text,group_revision bigint,state text,occurred_at timestamptz default now())`, `INSERT INTO notification_source_outbox VALUES ('a','d','e','x','p',1,'pending'),('a','d','e','y','p',2,'blocked'),('b','d','e','z','p',3,'pending')`} {
		if err = db.Exec(stmt).Error; err != nil {
			t.Fatal(err)
		}
	}
	old := global.DB
	global.DB = db
	defer func() { global.DB = old }()
	rows := []map[string]interface{}{{"id": "e"}, {"id": "unknown"}}
	attachAlarmNotifications("a", rows)
	traces, ok := rows[0]["notificationTrace"].([]alarmNotificationTrace)
	if !ok || len(traces) != 2 || traces[0].Action != "x" || traces[1].Revision != 2 || rows[1]["notificationTrace"] != nil {
		t.Fatal(rows)
	}
}
