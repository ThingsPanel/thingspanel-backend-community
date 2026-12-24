package devicemetadata

import (
	"context"

	"errors"
	"os"
	"sync"

	"encore.dev/beta/errs"
	"github.com/redis/go-redis/v9"
)

var debugRedis = sync.OnceValues(func() (*redis.Client, error) {
	opts, err := redis.ParseURL(os.Getenv("TP_DEVICE_DEBUG_REDIS_URL"))
	if err != nil {
		return nil, errors.New("device debug Redis is not configured")
	}
	opts.ContextTimeoutEnabled = true
	return redis.NewClient(opts), nil
})

// The recorder's keys contain only the external ID. Verify the original owner
// as well as the native device authorization before accessing either key.
func ownedDebugStore(ctx context.Context, tenant, external string) (*redis.Client, error) {
	if os.Getenv(readingsDSN) == "" {
		return nil, &errs.Error{Code: errs.Unavailable, Message: "debug registry is not configured"}
	}
	raw, err := mustRawTenantID()
	if err != nil || raw == "" || normalizePrincipalID(raw) != tenant {
		return nil, &errs.Error{Code: errs.NotFound, Message: "device not found"}
	}
	pool, err := readingsPool()
	if err != nil {
		return nil, runtimeUpstreamError(err)
	}
	var owned bool
	if err = pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.devices WHERE tenant_id=$1 AND id=$2)`, raw, external).Scan(&owned); err != nil {
		return nil, runtimeUpstreamError(err)
	}
	if !owned {
		return nil, &errs.Error{Code: errs.NotFound, Message: "device not found"}
	}
	c, err := debugRedis()
	if err != nil {
		return nil, runtimeUpstreamError(err)
	}
	return c, nil
}
