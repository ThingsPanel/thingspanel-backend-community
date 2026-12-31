package api

import (
	"net/http"
	"net/http/httptest"
	"project/pkg/endpoint"
	"project/pkg/utils"
	"testing"
)

func TestPluginManagementDirectSession(t *testing.T) {
	direct := &utils.UserClaims{DirectSession: true, Authority: "SYS_ADMIN"}
	for _, tc := range []struct {
		name   string
		claims *utils.UserClaims
		tokens []string
		key    bool
		status int
	}{
		{"direct", direct, []string{"one"}, false, 204},
		{"missing", nil, []string{"one"}, false, 403},
		{"ticket", &utils.UserClaims{Authority: "SYS_ADMIN"}, []string{"one"}, false, 403},
		{"delegated", &utils.UserClaims{DirectSession: true, Delegated: true}, []string{"one"}, false, 403},
		{"actor", &utils.UserClaims{DirectSession: true, ActorID: "actor"}, []string{"one"}, false, 403},
		{"mixed", direct, []string{"one"}, true, 403},
		{"duplicate", direct, []string{"one", "two"}, false, 403},
		{"combined", direct, []string{"one,two"}, false, 403},
		{"empty", direct, nil, false, 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := endpoint.NewCatalog()
			r.GET("/plugin/catalog", func(c *endpoint.Call) { c.Set("claims", tc.claims); c.Next() }, RequirePluginManagerSession, func(c *endpoint.Call) { c.Writer.WriteHeader(204) })
			req := httptest.NewRequest(http.MethodGet, "/plugin/catalog", nil)
			for _, v := range tc.tokens {
				req.Header.Add("X-Token", v)
			}
			if tc.key {
				req.Header.Add("X-Api-Key", "")
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != tc.status {
				t.Fatalf("got %d want %d", w.Code, tc.status)
			}
		})
	}
}
