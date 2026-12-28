package endpoint

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestOperationsSharePrefixButNotPermissions(t *testing.T) {
	r := NewScope()
	api := r.Group("/api/v1/user")
	api.GET("/detail", func(c *Call) { c.JSON(200, "me") })
	api.Use(func(c *Call) {
		if c.GetHeader("x-token") == "" {
			c.AbortWithStatus(401)
			return
		}
		c.Set("account", "a")
		c.Next()
	})
	api.GET("/:id", func(c *Call) {
		if c.FullPath() != "/api/v1/user/:id" || c.MustGet("account") != "a" {
			t.Fatal("wrong operation scope")
		}
		c.JSON(200, c.Param("id"))
	})
	handler := r.HTTPHandler()
	for _, tt := range []struct {
		path, token string
		status      int
		body        string
	}{
		{"/api/v1/user/detail", "", 200, "me"}, {"/api/v1/user/42", "", 401, ""}, {"/api/v1/user/42", "ok", 200, "42"},
		{"/api/v1/user/../user/detail", "ok", 400, "invalid path"}, {"/api/v1/user/detail/other", "ok", 404, "404"},
	} {
		req := httptest.NewRequest("GET", tt.path, nil)
		req.Header.Set("x-token", tt.token)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != tt.status || !strings.Contains(w.Body.String(), tt.body) {
			t.Errorf("%s got %d %q", tt.path, w.Code, w.Body.String())
		}
	}
}
func TestQueryTypesAndValidation(t *testing.T) {
	type Page struct {
		Page int `form:"page,default=1"`
	}
	var value struct {
		Page
		Limit uint8      `form:"limit" binding:"min=1"`
		When  *time.Time `form:"at"`
		IDs   []string   `form:"id"`
	}
	for _, tt := range []struct {
		query string
		valid bool
	}{
		{"limit=10&at=2026-12-25T04:00:00Z&id=a&id=b", true}, {"limit=256", false}, {"limit=0", false}, {"limit=1&at=oops", false},
	} {
		c := NewCall(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/?"+tt.query, nil))
		if err := c.DecodeQuery(&value); (err == nil) != tt.valid {
			t.Fatal(tt.query, err)
		}
		if tt.valid && (value.Page.Page != 1 || value.When == nil || len(value.IDs) != 2) {
			t.Fatal("incomplete binding")
		}
	}
}
