package platformconfig

import (
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"net"
	"net/url"
	"os"
	"testing"
	"time"
)

func TestBoardRange(t *testing.T) {
	now := time.Unix(3000000, 0)
	for _, tc := range []struct {
		q     string
		valid bool
	}{{"", true}, {"start_time=0&end_time=2592000", true}, {"start_time=0&end_time=2592001", false}, {"start_time=0", false}, {"start_time=8&end_time=7", false}, {"start_time=bad", false}, {"end_time=1&end_time=2", false}, {"end_time=9223372036854775807", false}} {
		q, _ := url.ParseQuery(tc.q)
		start, end, ok := boardRange(q, now)
		if ok != tc.valid || (tc.q == "" && end.Sub(start) != 48*time.Hour) {
			t.Fatal(tc)
		}
	}
}

func TestBoardStatisticsPostgres(t *testing.T) {
	dsn := os.Getenv("TP_PLATFORMCONFIG_TEST_DSN")
	if dsn == "" {
		t.Skip("dedicated platformconfig fixture required")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil || !net.ParseIP(cfg.Host).IsLoopback() || cfg.Database != "tp_takeover_platformconfig" || cfg.User != "platformconfig_fixture" {
		t.Fatal("dedicated loopback fixture required")
	}
	for _, f := range cfg.Fallbacks {
		if !net.ParseIP(f.Host).IsLoopback() {
			t.Fatal("non-local fallback")
		}
	}
	db := stdlib.OpenDB(*cfg)
	defer db.Close()
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`SET TIME ZONE 'UTC';
 CREATE TEMP TABLE users(authority text,created_at timestamptz);
 INSERT INTO users VALUES ('TENANT_ADMIN','2025-01-02'),('TENANT_ADMIN','2025-02-03'),('TENANT_USER','2025-02-03');
 CREATE TEMP TABLE devices(id text,tenant_id text,activate_flag text,is_online smallint,created_at timestamptz);
 INSERT INTO devices VALUES ('one','a','active',1,'2024-01-01'),('off','a','inactive',1,'2024-01-01'),('two','b','active',1,'2024-01-01');
 CREATE TEMP TABLE device_status_history(id int,tenant_id text,device_id text,status smallint,change_time timestamptz);
 INSERT INTO device_status_history VALUES(1,'a','one',1,'2024-01-01'),(2,'a','one',1,'2025-01-01 00:45'),(3,'a','one',0,'2025-01-01 01:10'),(4,'b','two',1,'2025-01-01 01:15'),(5,'a','one',1,'2025-01-01 02:30'),(6,'a','two',1,'2024-01-01'),(7,'a','two',0,'2025-01-01 01:30')`)
	if err != nil {
		t.Fatal(err)
	}
	check := func(query, expected string, args ...any) {
		t.Helper()
		var equal bool
		if err := db.QueryRow("SELECT ("+query+")::jsonb = '"+expected+"'::jsonb", args...).Scan(&equal); err != nil || !equal {
			t.Fatal(err, expected)
		}
	}
	check(boardDeviceSQL, `{"device_total":2,"device_on":1,"device_offline":1}`, "a", false, false)
	check(boardDeviceSQL, `{"device_total":1,"device_on":1,"device_offline":0}`, "a", false, true)
	check(boardDeviceSQL, `{"device_total":2,"device_on":2,"device_offline":0}`, "", true, true)
	jan := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	check(boardTenantSQL, `{"user_total":2,"user_added_yesterday":0,"user_added_month":1,"user_list_month":[{"mon":1,"num":1},{"mon":2,"num":1}]}`, jan.AddDate(0, 2, 0), jan.AddDate(0, 1, 0), jan)
	check(boardTrendSQL, `{"points":[{"timestamp":"2025-01-01T00:00:00+00:00","device_total":2,"device_online":1,"device_offline":1},{"timestamp":"2025-01-01T01:00:00+00:00","device_total":2,"device_online":0,"device_offline":2},{"timestamp":"2025-01-01T02:00:00+00:00","device_total":2,"device_online":1,"device_offline":1}]}`, "a", jan.Add(30*time.Minute), jan.Add(150*time.Minute))
}
