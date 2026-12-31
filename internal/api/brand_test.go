package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"project/internal/model"
	"project/internal/query"
	"project/pkg/endpoint"
)

func TestCommunityBrandReadOnly(t *testing.T) {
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
	if err = db.AutoMigrate(&model.Logo{}); err != nil {
		t.Fatal(err)
	}
	if err = db.Create(&model.Logo{ID: "site", SystemName: "ThingsPanel"}).Error; err != nil {
		t.Fatal(err)
	}
	prev := query.Logo
	query.Logo = &query.Use(db).Logo
	defer func() { query.Logo = prev }()
	for _, tc := range []struct {
		name, method, path, body string
		serve                    endpoint.Handler
	}{
		{"brand", http.MethodPut, "/api/v1/logo", `{"id":"site","system_name":"changed"}`, Controllers.LogoApi.UpdateLogo},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, body := range []string{"{", tc.body} {
				w := httptest.NewRecorder()
				r := httptest.NewRequest(tc.method, tc.path, strings.NewReader(body))
				r.Header.Set("Content-Type", "application/json")
				c := endpoint.NewCall(w, r)
				tc.serve(c)
				var reply struct {
					Code int `json:"code"`
				}
				if !c.IsAborted() || w.Code != http.StatusForbidden || json.Unmarshal(w.Body.Bytes(), &reply) != nil || reply.Code != 403 {
					t.Fatalf("expected edition denial before binding or storage, status=%d", w.Code)
				}
				if _, ok := c.Get("data"); ok {
					t.Fatal("unexpected response data")
				}
			}
		})
	}
	t.Run("default_brand_read", func(t *testing.T) {
		c := endpoint.NewCall(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/v1/logo", nil))
		Controllers.HandleLogoList(c)
		data, ok := c.Get("data")
		if !ok || len(c.Errors) != 0 {
			t.Fatal("default brand unavailable")
		}
		rows := data.(map[string]interface{})["list"].([]*model.Logo)
		if len(rows) != 1 || rows[0].SystemName != "ThingsPanel" {
			t.Fatal("default brand changed")
		}
	})
}
