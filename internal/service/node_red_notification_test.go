package service

import (
	"context"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"project/pkg/global"
	"testing"
	"time"
)

func TestNodeRedRetryTimestamp(t *testing.T) {
	db := miniredis.RunT(t)
	old := global.REDIS
	client := redis.NewClient(&redis.Options{Addr: db.Addr()})
	global.REDIS = client
	t.Cleanup(func() { global.REDIS = old; _ = client.Close() })

	n := NodeRedNotification{GroupID: "group", EventID: "evt", Text: "one"}
	stamp := func(tenant string) time.Time {
		at, err := nodeRedEventTime(context.Background(), "deployment", tenant, n)
		if err != nil {
			t.Fatal(err)
		}
		return at
	}
	first := stamp("tenant")
	n.Text = "changed"
	if !first.Equal(stamp("tenant")) {
		t.Fatal("retry must preserve timestamp for conflict detection")
	}
	stamp("other")
	n.GroupID = "other"
	stamp("tenant")
	if len(db.Keys()) != 3 {
		t.Fatal("tenant and policy must be isolated")
	}
	db.FastForward(24 * time.Hour)
	if len(db.Keys()) != 0 {
		t.Fatal("timestamps must expire")
	}
}
