package servicecredential

import (
	"net/http"
	"os"

	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
	"project/internal/pluginidentity"
	"project/pkg/endpoint"
)

// This review pilot is opt-in. It uses protected operator files and the actual
// native account, permission and managed runtime identity stores. The public
// gateway must block the runtime prefix and redact the browser callback.
// Route declaration is stable even without config; disabled handlers are 404.
const NetatmoReviewEnv = "TP_NETATMO_NATIVE_REVIEW"

type NetatmoReviewRoutes struct {
	browser http.Handler
	runtime http.Handler
}

func NewNetatmoReviewRoutes(db *gorm.DB, redisClient *redis.Client, signingKey []byte, permit func(OwnerPrincipal, string) bool) (*NetatmoReviewRoutes, error) {
	if os.Getenv(NetatmoReviewEnv) != "true" {
		return nil, nil
	}
	if db == nil || db.Dialector.Name() != "postgres" || redisClient == nil || permit == nil || len(signingKey) < 32 {
		return nil, ErrUnavailable
	}
	keys, e := LoadDiskKeyring(os.Getenv("TP_NETATMO_KEYRING_FILE"))
	if e != nil {
		return nil, ErrUnavailable
	}
	policy, e := loadNetatmoPolicy(os.Getenv("TP_NETATMO_POLICY_FILE"))
	if e != nil {
		return nil, ErrUnavailable
	}
	sqlDB, e := db.DB()
	if e != nil {
		return nil, ErrUnavailable
	}
	policy.permit = permit
	grants := NewGrantStore(sqlDB)
	browser := newNetatmoBrowserHTTP(browserAuthorization{NewBrowserSessionVerifier(sqlDB, redisClient, signingKey), grants}, policy, keys)
	runtime := newNetatmoRuntimeHTTP(grants, policy, keys, pluginidentity.NewStore(func() *gorm.DB { return db }))
	if browser == nil || runtime == nil {
		return nil, ErrUnavailable
	}
	return &NetatmoReviewRoutes{browser: browser, runtime: runtime}, nil
}

// Register before CORS, operation or access logging middleware. Native
// origin/session authentication is in browser, managed identity in runtime.
// No route uses generic voucher, API key or browser token for runtime.
func RegisterNetatmoReviewRoutes(router *endpoint.Scope, routes *NetatmoReviewRoutes) {
	disabled := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		http.NotFound(w, r)
	})
	var browser, runtime http.Handler = disabled, disabled
	if routes != nil && routes.browser != nil && routes.runtime != nil {
		browser, runtime = routes.browser, routes.runtime
	}
	for _, path := range []string{netatmoStartPath, netatmoStatusPath, netatmoFinishPath, netatmoDiscoveryPath, netatmoImportPath, netatmoDisconnectPath} {
		router.POST(path, endpoint.HTTP(browser))
	}
	for _, path := range []string{netatmoRuntimeListPath, netatmoRuntimePollPath} {
		router.POST(path, endpoint.HTTP(runtime))
	}
}
