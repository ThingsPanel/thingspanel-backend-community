package system

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"encore.app/internal/authcore"
	"github.com/alicebob/miniredis/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/redis/go-redis/v9"
)

func assertReadiness(t *testing.T, core *authcore.Service, status int, want ...readinessCheck) {
	t.Helper()
	w := httptest.NewRecorder()
	serveReadiness(w, httptest.NewRequest("GET", "/health", nil), core)
	var body struct {
		Code int             `json:"code"`
		Data readinessReport `json:"data"`
	}
	if json.Unmarshal(w.Body.Bytes(), &body) != nil || w.Code != status || body.Code != status || body.Data.Ready != (status == 200) || body.Data.SchemaVersion != readinessSchemaVersion || w.Header().Get("Cache-Control") != "no-store" || len(body.Data.Checks) != len(want) || strings.Contains(w.Body.String(), "127.0.0.1") {
		t.Fatalf("unexpected readiness: %d %s", w.Code, w.Body.String())
	}
	for i, check := range want {
		if body.Data.Checks[i] != check {
			t.Fatalf("want %+v, got %+v", check, body.Data.Checks[i])
		}
	}
}

func TestReadinessUnavailable(t *testing.T) {
	assertReadiness(t, nil, 503, readinessCheck{"database", false, "not_configured"}, readinessCheck{"redis", false, "not_configured"})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := runReadinessProbe(ctx, func(context.Context) string { return "" }); got != "timeout" {
		t.Fatal(got)
	}
	if got := runReadinessProbe(context.Background(), func(context.Context) string { panic("private detail") }); got != "unreachable" {
		t.Fatal(got)
	}
}

func TestReadinessPostgres(t *testing.T) {
	dsn := os.Getenv("TP_AUTH_TEST_DSN")
	if dsn == "" {
		t.Skip("requires isolated notification_test PostgreSQL")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil || cfg.Database != "notification_test" {
		t.Fatal("invalid test database")
	}
	db := stdlib.OpenDB(*cfg)
	defer db.Close()
	db.SetMaxOpenConns(1)
	exec := func(q string) {
		t.Helper()
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE TEMP TABLE sys_version(version_number integer)")
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr(), MaxRetries: -1})
	defer client.Close()
	core := &authcore.Service{Accounts: &authcore.SQLAccounts{DB: db}, Redis: client}
	database, cache, schema := readinessCheck{"database", true, ""}, readinessCheck{"redis", true, ""}, readinessCheck{"schema", true, ""}
	assertReadiness(t, core, 503, database, cache, readinessCheck{"schema", false, "schema_unreadable"})
	exec("INSERT INTO pg_temp.sys_version VALUES(24)")
	assertReadiness(t, core, 503, database, cache, readinessCheck{"schema", false, "schema_mismatch:have=24,want=25"})
	exec("INSERT INTO pg_temp.sys_version VALUES(25)")
	assertReadiness(t, core, 200, database, cache, schema)
	server.Close()
	assertReadiness(t, core, 503, database, readinessCheck{"redis", false, "unreachable"}, schema)
	if err := server.Restart(); err != nil {
		t.Fatal(err)
	}
	assertReadiness(t, core, 200, database, cache, schema)
	db.Close()
	assertReadiness(t, core, 503, readinessCheck{"database", false, "unreachable"}, cache, readinessCheck{"schema", false, "schema_unreadable"})
}
