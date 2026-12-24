package devicemetadata

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"sync"
	"time"

	"encore.dev/beta/errs"
	"github.com/redis/go-redis/v9"
)

// Shared with the recorder in internal/diagnostics/debug_recorder.go.
const (
	debugConfigPrefix = "tp:devdebug:cfg:"
	debugListPrefix   = "tp:devdebug:logs:"
	debugGrace        = 600 * time.Second
)

type debugConfig struct {
	Enabled         bool  `json:"enabled"`
	ExpireAt        int64 `json:"expire_at"`
	MaxItems        int   `json:"max_items"`
	PayloadMaxBytes int   `json:"payload_max_bytes"`
}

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

func enableDeviceDebug(ctx context.Context, c *redis.Client, id string, expiry int64) error {
	config, err := json.Marshal(debugConfig{true, expiry, 1000, 4096})
	if err != nil {
		return err
	}
	ttl := time.Until(time.Unix(expiry, 0).Add(debugGrace))
	if ttl <= debugGrace {
		return errors.New("debug session already expired")
	}
	_, err = c.TxPipelined(ctx, func(p redis.Pipeliner) error {
		p.Set(ctx, debugConfigPrefix+id, config, ttl)
		p.Expire(ctx, debugListPrefix+id, ttl)
		return nil
	})
	return err
}

func readDeviceDebug(ctx context.Context, c *redis.Client, id string) (debugConfig, string, error) {
	var cfg debugConfig
	raw, err := c.Get(ctx, debugConfigPrefix+id).Result()
	if errors.Is(err, redis.Nil) {
		return cfg, "", nil
	}
	if err != nil {
		return cfg, "", err
	}
	err = json.Unmarshal([]byte(raw), &cfg)
	return cfg, raw, err
}

// A stale stop must never clear a replacement session.
var stopDebugIfUnchanged = redis.NewScript(`if redis.call('GET',KEYS[1]) == ARGV[1] then return redis.call('DEL',KEYS[1]) end return 0`)

func deviceDebugEntries(ctx context.Context, c *redis.Client, id string, offset, limit int64) ([]deviceDebugEntry, int64, error) {
	p := c.TxPipeline()
	count := p.LLen(ctx, debugListPrefix+id)
	rows := p.LRange(ctx, debugListPrefix+id, offset, offset+limit-1)
	if _, err := p.Exec(ctx); err != nil {
		return nil, 0, err
	}
	entries := make([]deviceDebugEntry, 0, len(rows.Val()))
	for _, raw := range rows.Val() {
		var record struct {
			DeviceID                          string    `json:"device_id"`
			Time                              time.Time `json:"ts"`
			Direction, Action, Outcome, Error string
		}
		if err := json.Unmarshal([]byte(raw), &record); err != nil || record.DeviceID != id || record.Time.IsZero() {
			return nil, 0, errors.New("invalid device debug entry")
		}
		entries = append(entries, deviceDebugEntry{Raw: raw, Time: record.Time, Direction: record.Direction, Action: record.Action, Outcome: record.Outcome, Error: record.Error})
	}
	return entries, count.Val(), nil
}

// deviceDebugEntry is one stored debug log entry. Payload is deliberately not decoded.
type deviceDebugEntry struct {
	Raw       string
	Time      time.Time
	Direction string
	Action    string
	Outcome   string
	Error     string
}
