package service

import (
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/sirupsen/logrus"
)

type recordingStatusPublisher struct {
	deviceID string
	source   string
	calls    int
}

func (p *recordingStatusPublisher) PublishStatusOffline(deviceID, source string) error {
	p.deviceID = deviceID
	p.source = source
	p.calls++
	return nil
}

func TestHeartbeatMonitorIgnoresExpiryWhenLeaseWasRefreshed(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	server.Set("device:device-a:heartbeat", "1")
	publisher := &recordingStatusPublisher{}
	monitor := NewHeartbeatMonitor(client, publisher, logrus.New())
	defer monitor.Stop()

	monitor.handleExpiredKey(&redis.Message{Payload: "device:device-a:heartbeat"})

	if publisher.calls != 0 {
		t.Fatalf("offline transition published %d times for a refreshed lease", publisher.calls)
	}
}

func TestHeartbeatMonitorPublishesExpiryWhenLeaseIsAbsent(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	publisher := &recordingStatusPublisher{}
	monitor := NewHeartbeatMonitor(client, publisher, logrus.New())
	defer monitor.Stop()

	monitor.handleExpiredKey(&redis.Message{Payload: "device:device-b:timeout"})

	if publisher.calls != 1 || publisher.deviceID != "device-b" || publisher.source != "timeout_expired" {
		t.Fatalf("unexpected expiry publication: %+v", publisher)
	}
}
