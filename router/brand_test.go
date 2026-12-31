package router

import (
	"encoding/json"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"net/http/httptest"
	"os"
	"project/internal/model"
	"project/internal/query"
	"strings"
	"testing"
)

func TestCommunityBrandRoutes(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Chdir(".."); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(wd)
	db, e := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if e != nil {
		t.Fatal(e)
	}
	pool, _ := db.DB()
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	if e = db.AutoMigrate(&model.Logo{}); e != nil {
		t.Fatal(e)
	}
	if e = db.Create(&model.Logo{ID: "site", SystemName: "ThingsPanel"}).Error; e != nil {
		t.Fatal(e)
	}
	old := query.Logo
	query.Logo = &query.Use(db).Logo
	defer func() { query.Logo = old }()

	h := RouterInit()
	for _, tc := range []struct{ method, path string }{{"GET", "/api/v1/logo"}, {"PUT", "/api/v1/logo"}} {
		t.Run(tc.method+tc.path, func(t *testing.T) {
			w := httptest.NewRecorder()
			r := httptest.NewRequest(tc.method, tc.path, strings.NewReader("{}"))
			r.Header.Set("Content-Type", "application/json")
			h.ServeHTTP(w, r)
			var body struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			}
			_ = json.Unmarshal(w.Body.Bytes(), &body)
			t.Logf("http=%d code=%d", w.Code, body.Code)
			expectedHTTP, expectedCode := 200, 100000
			switch {
			case tc.method == "GET":
				expectedCode = 200
				if !strings.Contains(w.Body.String(), "ThingsPanel") {
					t.Fatal("missing brand")
				}
			case tc.method == "PUT":
				expectedHTTP, expectedCode = 401, 40100
			}
			if w.Code != expectedHTTP || body.Code != expectedCode {
				t.Fatalf("want %d/%d, got %d/%d", expectedHTTP, expectedCode, w.Code, body.Code)
			}
		})
	}
}
