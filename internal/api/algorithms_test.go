package api

import (
	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"os"
	"project/internal/algorithm"
	"project/pkg/global"
	"strings"

	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"project/pkg/utils"
)

func TestAlgorithmRoutesRejectUnauthorized(t *testing.T) {
	for _, test := range []struct {
		authority, tenant string
		status            int
	}{
		{"", "t", 401}, {"TENANT_USER", "t", 403}, {"TENANT_ADMIN", "", 401},
	} {
		engine := gin.New()
		group := engine.Group("/api/v1", func(c *gin.Context) {
			if test.authority != "" {
				c.Set("claims", &utils.UserClaims{ID: "u", Authority: test.authority, TenantID: test.tenant})
			}
		})
		RegisterAlgorithms(group)
		if len(engine.Routes()) != 7 {
			t.Fatal("unexpected algorithm routes")
		}
		for _, route := range engine.Routes() {
			req := httptest.NewRequest(route.Method, route.Path, nil)
			req.Header.Set("x-token", "session")
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, req)
			if w.Code != test.status {
				t.Errorf("%s: %d", route.Path, w.Code)
			}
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
	r := gin.New()
	v := r.Group("/api/v1", func(c *gin.Context) {
		c.Set("claims", &utils.UserClaims{ID: "user", TenantID: "tenant", Authority: "TENANT_ADMIN"})
	})
	RegisterAlgorithms(v)
	for _, id := range []string{"trend", "anomaly", "moving-average", "predictive-maintenance"} {
		req := httptest.NewRequest("POST", "/api/v1/algorithms/install", strings.NewReader(`{"tenant_id":"other","algorithm_id":"`+id+`"}`))
		req.Header.Set("x-token", "session")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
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
