package service

import (
	"context"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"net/http"
	"net/http/httptest"
	"project/pkg/global"
	"testing"
)

func TestNodeRedPolicyDirectory(t *testing.T) {
	db := miniredis.RunT(t)
	old := global.REDIS
	global.REDIS = redis.NewClient(&redis.Options{Addr: db.Addr()})
	defer func() { global.REDIS.Close(); global.REDIS = old }()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer session" || r.URL.Path != "/api/v2/notification-default-policy" {
			t.Error("wrong session or path")
		}
		w.Write([]byte(`{"code":200,"data":{"availablePolicies":[{"nativeGroupId":"one","name":"ops","eventType":"direct","ready":true,"published":true},{"nativeGroupId":"two","eventType":"alarm","ready":true,"published":true},{"nativeGroupId":"three","eventType":"direct","ready":false,"published":true}]}}`))
	}))
	defer srv.Close()
	t.Setenv("NOTIFICATION_ENCORE_BASE_URL", srv.URL)
	ctx := context.Background()
	RefreshNodeRedPolicies(ctx, "a", "session")
	list, err := NodeRedPolicies(ctx, "a")
	if err != nil || len(list) != 1 || list[0] != (NodeRedPolicy{"one", "ops"}) {
		t.Fatalf("%v %v", list, err)
	}
	if _, err := NodeRedPolicies(ctx, "b"); err == nil {
		t.Fatal("cross-tenant list")
	}
}
