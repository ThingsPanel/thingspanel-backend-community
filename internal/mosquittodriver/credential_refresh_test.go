package mosquittodriver

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	bc "project/internal/brokercontract"
)

func TestTemporaryRefreshFailurePreservesSubscriptionAndDeliveryUntilExpiry(t *testing.T) {
	for _, status := range []int{0, http.StatusServiceUnavailable} {
		name := http.StatusText(status)
		if status == 0 {
			name = "timeout"
		}
		t.Run(name, func(t *testing.T) {
			const filter = "devices/attributes/set/device-a/+"
			const topic = "devices/attributes/set/device-a/cmd-1"
			grant := testGrant()
			grant.Policy.Subscribe = []string{filter}
			var unavailable atomic.Bool
			d := newTestDriver(t, func(w http.ResponseWriter, r *http.Request) {
				if !unavailable.Load() {
					_ = json.NewEncoder(w).Encode(grant)
					return
				}
				if status != 0 {
					w.WriteHeader(status)
					return
				}
				_, _ = io.Copy(io.Discard, r.Body)
				<-r.Context().Done()
			}, 2)
			if !d.Begin(1, "client", "token", "", "127.0.0.1", 4) || !poll(t, d).Allow {
				t.Fatal("initial authentication failed")
			}
			d.Connected(1)
			if !d.Authorize(1, 4, filter, 0, 1, false) {
				t.Fatal("initial subscription denied")
			}

			unavailable.Store(true)
			d.mu.Lock()
			d.sessions[1].refreshAt = time.Now().Add(-time.Second)
			d.mu.Unlock()
			d.Tick()
			deadline := time.Now().Add(time.Second)
			for {
				d.mu.Lock()
				refreshing := d.sessions[1].refreshing
				d.mu.Unlock()
				if !refreshing {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("refresh did not finish")
				}
				time.Sleep(time.Millisecond)
			}

			current, err := d.snapshot(1)
			if err != nil || !current.ExpiresAt.Equal(grant.ExpiresAt) || !d.Authorize(1, 4, filter, 0, 1, false) {
				t.Fatalf("temporary refresh failure changed the existing grant: %v", err)
			}
			payload := []byte(`{"xx":12}`)
			frame, err := bc.EncodeCommandFrame(bc.CommandFrame{
				CommandID: "cmd-1", TenantID: grant.Principal.TenantID, TargetDeviceID: grant.Principal.DeviceID,
				RouteEpoch: grant.RouteEpoch, MappingVersion: grant.MappingVersion, WireTopic: topic,
				ExpiresAt: time.Now().Add(time.Minute).UnixMilli(), Payload: payload,
			}, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			got, rewritten, err := d.Outgoing(1, topic, frame, 1, false)
			if err != nil || !rewritten || !bytes.Equal(got, payload) {
				t.Fatalf("attribute delivery after temporary failure: payload=%q rewritten=%v err=%v", got, rewritten, err)
			}
			d.mu.Lock()
			d.sessions[1].grant.ExpiresAt = time.Now().Add(-time.Second)
			d.mu.Unlock()
			if _, _, err := d.Outgoing(1, topic, frame, 1, false); err == nil || d.Authorize(1, 4, filter, 0, 1, false) {
				t.Fatal("expired grant still permits delivery or subscription")
			}
		})
	}
}

// Exercises the real driver's cached grant and owner-refresh HTTP path. No fake
// disconnect is claimed: denied refresh revokes all delivery/WRITE permissions.
func TestCredentialRevocationRefreshInvalidatesConnectedSession(t *testing.T) {
	var revoked atomic.Bool
	d := newTestDriver(t, func(w http.ResponseWriter, r *http.Request) {
		if revoked.Load() {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		json.NewEncoder(w).Encode(testGrant())
	}, 2)
	if !d.Begin(1, "client-revoke", "old-token", "", "127.0.0.1", 4) || !poll(t, d).Allow {
		t.Fatal("initial authentication failed")
	}
	d.Connected(1)
	if !d.Authorize(1, 2, "devices/telemetry", 10, 1, false) {
		t.Fatal("initial grant missing")
	}
	revoked.Store(true)
	d.mu.Lock()
	d.sessions[1].refreshAt = time.Now().Add(-time.Second)
	d.mu.Unlock()
	d.Tick()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		d.mu.Lock()
		done := !d.sessions[1].refreshing
		d.mu.Unlock()
		if done {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if d.Authorize(1, 2, "devices/telemetry", 10, 1, false) || d.Authorize(1, 1, "devices/command/device-a/id", 10, 1, false) || d.Authorize(1, 4, "devices/command/device-a/+", 0, 1, false) {
		t.Fatal("revoked cached grant still authorizes publish, delivery or subscribe")
	}
	if !d.Begin(2, "client-reconnect", "old-token", "", "127.0.0.1", 4) || poll(t, d).Allow {
		t.Fatal("revoked credential reconnected")
	}
}
