package mqttadapter

import (
	"context"
	"errors"
	"project/internal/uplink"
	"testing"
	"time"
)

func TestTelemetryAckCommitBoundary(t *testing.T) {
	t.Setenv("TP_TELEMETRY_PIPELINE", "1")
	bus := uplink.NewBus(uplink.BusConfig{BufferSize: 2}, nil)
	a := NewAdapter(bus, nil, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	a.SetContext(ctx)
	done := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() { done <- a.publishIngress(&uplink.DeviceMessage{Type: "telemetry"}) }()
	}
	read := func() chan<- error {
		select {
		case msg := <-bus.SubscribeTelemetry():
			if msg.CommitResult == nil {
				t.Fatal("missing commit result")
			}
			return msg.CommitResult
		case <-ctx.Done():
			t.Fatal("concurrent deliveries blocked")
			return nil
		}
	}
	first, second := read(), read()
	select {
	case <-done:
		t.Fatal("accepted before commit")
	default:
	}
	second <- nil
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	failure := errors.New("rollback")
	first <- failure
	if err := <-done; err != failure {
		t.Fatalf("rollback was not reported: %v", err)
	}
	t.Setenv("TP_TELEMETRY_PIPELINE", "0")
	if err := a.publishIngress(&uplink.DeviceMessage{Type: "telemetry"}); err != nil {
		t.Fatal(err)
	}
	if (<-bus.SubscribeTelemetry()).CommitResult != nil {
		t.Fatal("legacy mode waited for commit")
	}
}
