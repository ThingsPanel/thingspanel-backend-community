package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"project/internal/northbound"
	"project/pkg/endpoint"
	"testing"
)

func TestCloudNorthboundProxy(t *testing.T) {
	old := northbound.Current()
	defer northbound.Configure(old)
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RequestURI() != "/v1/connectors?limit=1" || r.Header.Get("Authorization") != "Bearer test-user" {
			t.Error("unexpected forwarded request")
		}
		w.WriteHeader(200)
	}))
	defer fake.Close()
	cfg := old
	cfg.EncoreBaseURL = fake.URL
	northbound.Configure(cfg)
	e := endpoint.NewScope()
	e.Any("/api/v1/northbound/*path", new(NorthboundSourceApi).HandleProxy)
	for _, tc := range []struct {
		path, token string
		want        int
	}{{"connectors?limit=1", "test-user", 200}, {"connectors", "", 401}, {"inbox/events", "test-user", 404}, {"subscriptions", "test-user", 404}, {"connections/../inbox", "test-user", 400}} {
		req := httptest.NewRequest("GET", "/api/v1/northbound/"+tc.path, nil)
		ctx, cancel := context.WithCancel(req.Context())
		defer cancel()
		req = req.WithContext(ctx)
		req.Header.Set("x-token", tc.token)
		w := httptest.NewRecorder()
		e.HTTPHandler().ServeHTTP(w, req)
		if w.Code != tc.want {
			t.Errorf("%s got %d", tc.path, w.Code)
		}
	}
}
