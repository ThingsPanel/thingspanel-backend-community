package service

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"project/internal/automationbridge"
	"project/pkg/global"
	"time"
)

type NodeRedNotification = automationbridge.NodeRedNotification

func QueueNodeRedNotification(ctx context.Context, tenant string, n NodeRedNotification) (string, int) {
	if global.REDIS == nil || !automationbridge.NativeEnabled() {
		return "", http.StatusServiceUnavailable
	}
	client, err := automationbridge.NewClient()
	if err != nil {
		return "", http.StatusServiceUnavailable
	}
	at, err := nodeRedEventTime(ctx, automationbridge.Deployment(), tenant, n)
	if err != nil {
		return "", http.StatusServiceUnavailable
	}
	return client.Notify(ctx, tenant, n, at)
}

func nodeRedEventTime(ctx context.Context, deployment, tenant string, n NodeRedNotification) (time.Time, error) {
	// Core includes timestamps in the intent digest. Freeze only the time across
	// concurrent retries, leaving content conflicts for the Core to reject.
	hash := func(v string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(v)))[:32] }
	event := hash("node-red:event:" + n.EventID)
	action := hash("node-red:policy:" + n.GroupID)
	key := "node-red-" + event + "-" + action
	stamp := "nr:time:" + hash(deployment+"\x00"+tenant) + ":" + key
	if err := global.REDIS.SetNX(ctx, stamp, time.Now().UTC().Format(time.RFC3339Nano), 24*time.Hour).Err(); err != nil {
		return time.Time{}, err
	}
	raw, err := global.REDIS.Get(ctx, stamp).Result()
	if err != nil {
		return time.Time{}, err
	}
	return time.Parse(time.RFC3339Nano, raw)
}
