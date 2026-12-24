package devicemetadata

import (
	"context"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"testing"
	"time"
)

func TestDeviceDebugStore(t *testing.T) {
	server := miniredis.RunT(t)
	c := redis.NewClient(&redis.Options{Addr: server.Addr()})
	defer c.Close()
	ctx := context.Background()
	expiry := time.Now().Unix() + 60
	if err := enableDeviceDebug(ctx, c, "dev", expiry); err != nil {
		t.Fatal(err)
	}
	cfg, raw, err := readDeviceDebug(ctx, c, "dev")
	if err != nil || !cfg.Enabled || cfg.ExpireAt != expiry || cfg.MaxItems != 1000 || cfg.PayloadMaxBytes != 4096 {
		t.Fatalf("bad config: %+v %v", cfg, err)
	}
	if err = enableDeviceDebug(ctx, c, "dev", expiry+30); err != nil {
		t.Fatal(err)
	}
	if n, err := stopDebugIfUnchanged.Run(ctx, c, []string{debugConfigPrefix + "dev"}, raw).Int(); err != nil || n != 0 {
		t.Fatalf("stale stop: %v %v", n, err)
	}
	if err = c.LPush(ctx, debugListPrefix+"dev", `{"device_id":"dev","ts":"2026-12-23T00:00:00Z","action":"read","outcome":"ok","payload":"private"}`).Err(); err != nil {
		t.Fatal(err)
	}
	rows, count, err := deviceDebugEntries(ctx, c, "dev", 0, 10)
	if err != nil || count != 1 || len(rows) != 1 || debugLogFromEntry("dev", rows[0]).Message != "read ok" {
		t.Fatalf("log page: %d %v", count, err)
	}
	c.LPush(ctx, debugListPrefix+"dev", `{"device_id":"other","ts":"2026-12-23T00:00:00Z"}`)
	if _, _, err = deviceDebugEntries(ctx, c, "dev", 0, 10); err == nil {
		t.Fatal("accepted mismatched device")
	}
	server.FastForward(12 * time.Minute)
	if server.Exists(debugConfigPrefix + "dev") {
		t.Fatal("debug config did not expire")
	}
}
