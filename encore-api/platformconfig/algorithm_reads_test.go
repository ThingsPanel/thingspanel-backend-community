package platformconfig

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

func TestAlgorithmReadsPostgres(t *testing.T) {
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
	exec := func(query string) {
		t.Helper()
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	exec(`SET search_path=pg_temp;
 CREATE TEMP TABLE users(id text,tenant_id text,authority text,status text);
 CREATE TEMP TABLE casbin_rule(ptype text,v0 text,v1 text,v2 text);
 INSERT INTO users VALUES('unit-test','test-tenant','TENANT_ADMIN','N');
 CREATE TEMP TABLE devices(id text,tenant_id text,device_config_id text);
 CREATE TEMP TABLE device_configs(id text,tenant_id text);
 CREATE TEMP TABLE algorithm_installs(tenant_id text,algorithm_id text);
 CREATE TEMP TABLE algorithm_bindings(tenant_id text,scope text,scope_id text,algorithm_id text,input_key text,output_key text,sample_count int,enabled bool);
 CREATE TEMP TABLE algorithm_runs(id bigint,tenant_id text,device_id text,algorithm_id text,output_key text,created_at timestamptz,value double precision,error text);
 INSERT INTO devices VALUES('one','test-tenant','tpl'),('two','foreign','tpl');
 INSERT INTO device_configs VALUES('tpl','test-tenant');
 INSERT INTO algorithm_installs VALUES('test-tenant','trend'),('foreign','anomaly');
 INSERT INTO algorithm_bindings VALUES('test-tenant','template','tpl','trend','a','b',4,true),
 ('test-tenant','template','tpl','anomaly','x','y',3,true),
 ('test-tenant','device','one','trend','a','b',7,false),
 ('foreign','device','one','anomaly','bad','secret',7,true);
 INSERT INTO algorithm_runs SELECT i,'test-tenant','one','trend','result',now(),i,'' FROM generate_series(1,52)i;
 INSERT INTO algorithm_runs VALUES (53,'foreign','one','anomaly','secret',now(),NULL,'secret')`)
	t.Setenv("TP_ALGORITHM_CATALOG_JSON", testAlgorithmRegistry)
	svc := &Service{database: db}
	call := func(handler http.HandlerFunc, query string, want int) json.RawMessage {
		t.Helper()
		req := httptest.NewRequest("GET", "/?"+query, nil)
		req.Header.Set("X-Token", "test")
		rec := httptest.NewRecorder()
		handler(rec, req)
		if rec.Code != want || strings.Contains(rec.Body.String(), "secret") || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
		var envelope struct{ Data json.RawMessage }
		if want == 200 && json.Unmarshal(rec.Body.Bytes(), &envelope) != nil {
			t.Fatal(rec.Body.String())
		}
		return envelope.Data
	}
	var catalog []catalogAlgorithm
	if err := json.Unmarshal(call(svc.Algorithms, "tenant_id=foreign", 200), &catalog); err != nil || len(catalog) != 2 || !catalog[0].Installed || catalog[1].Installed {
		t.Fatal(err, catalog)
	}
	t.Setenv("TP_ALGORITHM_CATALOG_JSON", "")
	call(svc.Algorithms, "", 503)
	exec("UPDATE users SET authority='TENANT_USER'")
	call(svc.Algorithms, "", 403)
}

const testAlgorithmRegistry = `[{"id":"trend","name":"Trend","version":"1"},{"id":"anomaly","name":"Anomaly","version":"1"}]`

func TestAlgorithmRegistry(t *testing.T) {
	for _, raw := range []string{"", "[]", "null", strings.ReplaceAll(testAlgorithmRegistry, "anomaly", "trend"), strings.Replace(testAlgorithmRegistry, `"version":"1"`, `"version":"1","installed":true`, 1)} {
		t.Setenv("TP_ALGORITHM_CATALOG_JSON", raw)
		if _, ok := configuredAlgorithms(); ok {
			t.Fatal("invalid registry accepted", raw)
		}
	}
	t.Setenv("TP_ALGORITHM_CATALOG_JSON", testAlgorithmRegistry)
	if list, ok := configuredAlgorithms(); !ok || len(list) != 2 {
		t.Fatal("missing registry")
	}
	for _, key := range []string{"", "mixed"} {
		req := httptest.NewRequest("GET", "/", nil)
		if key != "" {
			req.Header.Set("X-Token", "test")
			req.Header.Set("X-Api-Key", key)
		}
		w := httptest.NewRecorder()
		(&Service{}).Algorithms(w, req)
		if w.Code != 401 {
			t.Fatal(w.Code)
		}
	}
}
