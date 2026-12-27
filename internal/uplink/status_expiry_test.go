package uplink

import (
	"context"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/sirupsen/logrus"
)

func TestExpiryLeaseStillExpiredRechecksDelayedNotification(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	server.Set("device:device-a:heartbeat", "renewed")

	if expiryLeaseStillExpired(context.Background(), client, logrus.New(), "device-a", "heartbeat_expired") {
		t.Fatal("delayed heartbeat expiry was accepted despite a renewed lease")
	}
	if !expiryLeaseStillExpired(context.Background(), client, logrus.New(), "device-a", "timeout_expired") {
		t.Fatal("timeout expiry was rejected when its lease was absent")
	}
	if !expiryLeaseStillExpired(context.Background(), client, logrus.New(), "device-a", "status_message") {
		t.Fatal("non-expiry status was unexpectedly rejected")
	}
}
