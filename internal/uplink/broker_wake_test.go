package uplink

import (
	"testing"
	"time"
)

func TestBrokerWakeCoalescesOnlyDurableHints(t *testing.T) {
	bus := NewBus(BusConfig{BufferSize: 1}, nil)
	hint := &DeviceMessage{TenantID: "tenant", DeviceID: "device", Type: MessageTypeStatus, Metadata: map[string]interface{}{"source": "broker_connection"}}
	if err := bus.WakeBrokerProjection(hint); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- bus.WakeBrokerProjection(hint) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("full hint queue blocked ingress")
	}
	if err := bus.WakeBrokerProjection(&DeviceMessage{Type: MessageTypeTelemetry}); err == nil {
		t.Fatal("telemetry cannot be coalesced")
	}
	bus.Close()
	if err := bus.WakeBrokerProjection(hint); err != ErrBusClosed {
		t.Fatalf("closed bus: %v", err)
	}
}
