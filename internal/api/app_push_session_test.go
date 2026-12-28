package api

import (
	"context"
	"github.com/alicebob/miniredis/v2"
	"github.com/glebarez/sqlite"
	"github.com/golang-jwt/jwt"
	"github.com/redis/go-redis/v9"
	"github.com/spf13/viper"
	"gorm.io/gorm"
	"net/http"
	"net/http/httptest"
	"project/internal/dal"
	"project/internal/middleware"
	"project/pkg/endpoint"
	"project/pkg/global"
	"project/pkg/utils"
	"testing"
	"time"
)

func nativeTestToken(key string, claims utils.UserClaims) (string, error) {
	claims.StandardClaims = jwt.StandardClaims{Id: "native-session", ExpiresAt: time.Now().Add(time.Hour).Unix()}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(key))
}
func seedSessionAccount(t *testing.T, db *gorm.DB, id, tenant, authority string) {
	t.Helper()
	if err := db.Exec("CREATE TEMP TABLE users(id text,tenant_id text,authority text,status text, auth_version bigint)").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO users VALUES (?,?,?,'N',0)", id, tenant, authority).Error; err != nil {
		t.Fatal(err)
	}
}
func TestAppPushSessionRevocation(t *testing.T) {
	old := global.REDIS
	global.REDIS = redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
	client := global.REDIS
	t.Cleanup(func() { client.Close() })
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	pool, _ := db.DB()
	pool.SetMaxOpenConns(1)
	oldDB := global.DB
	global.DB = db
	t.Cleanup(func() { global.DB = oldDB; pool.Close() })
	seedSessionAccount(t, db, "member", "tenant", "TENANT_USER")
	t.Cleanup(func() { global.REDIS = old })
	key, timeout := viper.Get("jwt.key"), viper.Get("session.timeout")
	viper.Set("jwt.key", "app-session-fixture")
	viper.Set("session.timeout", 60)
	t.Cleanup(func() { viper.Set("jwt.key", key); viper.Set("session.timeout", timeout) })
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, utils.UserClaims{ID: "member", TenantID: "tenant", Authority: "TENANT_USER", StandardClaims: jwt.StandardClaims{Id: "native-fixture", ExpiresAt: time.Now().Add(5 * time.Minute).Unix()}}).SignedString([]byte("app-session-fixture"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	global.REDIS.Set(ctx, token, "1", time.Minute)
	marker := dal.AppPushSessionKey(token)
	global.REDIS.Set(ctx, marker, "1", time.Minute)
	engine := endpoint.NewScope()
	engine.GET("/session", middleware.JWTAuth(), func(c *endpoint.Call) { c.Status(204) })
	request := func(value string) int {
		r := httptest.NewRequest("GET", "/session", nil)
		r.Header.Set("x-token", value)
		w := httptest.NewRecorder()
		engine.HTTPHandler().ServeHTTP(w, r)
		return w.Code
	}
	if request(token) != 204 {
		t.Fatal("valid session rejected")
	}
	ttl := global.REDIS.TTL(ctx, marker).Val()
	if ttl <= 0 || ttl > time.Minute {
		t.Fatal("community API modified the session TTL", ttl)
	}
	if err := db.Exec("UPDATE users SET auth_version=1").Error; err != nil || request(token) != 401 {
		t.Fatal("stale auth version accepted")
	}
	if err := global.REDIS.Del(ctx, token, dal.AppPushSessionKey(token)).Err(); err != nil {
		t.Fatal(err)
	}
	if request(token) != 401 || global.REDIS.Exists(ctx, marker).Val() != 0 {
		t.Fatal("logout marker was resurrected")
	}
	global.REDIS.Set(ctx, "invalid-token", "1", time.Minute)
	if request("invalid-token") != 401 || global.REDIS.TTL(ctx, "invalid-token").Val() > time.Minute {
		t.Fatal("invalid JWT refreshed session")
	}
}

func TestAppDirectoryRequiresScopedCredential(t *testing.T) {
	reader := NewNotificationMemberReader(NotificationMemberReaderConfig{Token: "fixture-token-at-least-32-characters", AllowedDeploymentIDs: []string{"source"}})
	engine := endpoint.NewScope()
	engine.GET("/devices/:id", reader.GetAppDevice)
	for _, tc := range []struct {
		token, deployment, query string
		status                   int
	}{
		{"", "source", "tenantId=tenant", 401},
		{"fixture-token-at-least-32-characters", "other", "tenantId=tenant", 403},
		{"fixture-token-at-least-32-characters", "source", "tenantId=invalid/tenant", 400},
		{"fixture-token-at-least-32-characters", "source", "tenantId=tenant&tenantId=other", 400},
	} {
		r := httptest.NewRequest(http.MethodGet, "/devices/device?"+tc.query, nil)
		r.Header.Set("Authorization", "Bearer "+tc.token)
		r.Header.Set("X-Notification-Deployment", tc.deployment)
		w := httptest.NewRecorder()
		engine.HTTPHandler().ServeHTTP(w, r)
		if w.Code != tc.status || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("private device route scope", w.Code)
		}
	}
}
