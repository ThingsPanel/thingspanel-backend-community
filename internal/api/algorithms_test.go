package api

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"project/internal/algorithm"
	"project/pkg/global"
	"project/pkg/utils"

	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"project/pkg/endpoint"
)

func TestAlgorithmRoutesRejectUnauthorized(t *testing.T) {
	for _, test := range []struct {
		authority, tenant, token string
		status, code             int
	}{
		{"", "t", "session", 401, 200001},
		{"TENANT_USER", "t", "session", 403, 201001},
		{"TENANT_ADMIN", "", "session", 401, 200001},
		{"TENANT_ADMIN", "t", " ", 401, 200001},
		{"SYS_ADMIN", " ", "session", 401, 200001},
	} {
		engine := endpoint.NewScope()
		group := engine.Group("/api/v1", func(c *endpoint.Call) {
			if test.authority != "" {
				c.Set("claims", &utils.UserClaims{ID: "u", Authority: test.authority, TenantID: test.tenant})
			}
		})
		RegisterAlgorithms(group)
		if len(engine.Operations()) != 7 {
			t.Fatal("unexpected algorithm routes")
		}
		handler := engine.HTTPHandler()
		for _, route := range engine.Operations() {
			req := httptest.NewRequest(route.Method, route.Path, nil)
			req.Header.Set("x-token", test.token)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			var resp struct{ Code int }
			if json.Unmarshal(w.Body.Bytes(), &resp) != nil || w.Code != test.status || resp.Code != test.code {
				t.Errorf("%s: HTTP %d, code %d", route.Path, w.Code, resp.Code)
			}
		}
	}
}

func TestAlgorithmTenantUsesAuthenticatedScope(t *testing.T) {
	for _, role := range []string{"TENANT_ADMIN", "SYS_ADMIN"} {
		c := endpoint.NewCall(httptest.NewRecorder(), nil)
		c.Request = httptest.NewRequest("GET", "/?tenant_id=other", nil)
		c.Request.Header.Set("x-token", "session")
		claims := &utils.UserClaims{ID: "user", Authority: role, TenantID: " tenant "}
		c.Set("claims", claims)
		if id, ok := algorithmTenant(c); !ok || id != "tenant" || claims.TenantID != " tenant " {
			t.Fatalf("%s should use the authenticated tenant without changing session claims", role)
		}
	}
}

func TestAlgorithmInstallAPI(t *testing.T) {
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
	must(tx.AutoMigrate(&algorithm.Installation{}))
	previous := global.DB
	defer func() { global.DB = previous }()
	global.DB = tx
	r := endpoint.NewScope()
	v := r.Group("/api/v1", func(c *endpoint.Call) {
		c.Set("claims", &utils.UserClaims{ID: "user", TenantID: "tenant", Authority: "TENANT_ADMIN"})
	})
	RegisterAlgorithms(v)
	handler := r.HTTPHandler()
	for _, id := range []string{"trend", "anomaly", "moving-average", "predictive-maintenance"} {
		req := httptest.NewRequest("POST", "/api/v1/algorithms/install", strings.NewReader(`{"tenant_id":"other","algorithm_id":"`+id+`"}`))
		req.Header.Set("x-token", "session")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		want := 200
		if id == "predictive-maintenance" {
			want = 400
		}
		if w.Code != want {
			t.Fatalf("%s got %d: %s", id, w.Code, w.Body.String())
		}
	}
	var installs []algorithm.Installation
	must(tx.Find(&installs).Error)
	if len(installs) != 3 {
		t.Fatalf("expected three installations: %v", installs)
	}
	for _, row := range installs {
		if row.TenantID != "tenant" {
			t.Fatal("unexpected tenant", row)
		}
	}
}
