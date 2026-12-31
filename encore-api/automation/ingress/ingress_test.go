package ingress_test

import (
	"testing"
	"time"

	"encore.app/automation/domain"
	"encore.app/automation/store"

	"github.com/ThingsPanel/thingspanel-common-components/pkg/sceneautomation/ingress"
)

var base = time.Date(2026, 10, 23, 10, 0, 0, 0, time.UTC)

// The shared module owns normalization cases. This host only checks that
// a packet can feed its store directly, with no host-specific conversion.
func TestIngestEventContract(t *testing.T) {
	var events []store.IngestEvent
	var err error
	events, err = ingress.Normalize(ingress.ClassTelemetry, ingress.Envelope{
		TenantID: "t1", DeviceID: "d1", MessageID: "m1", Values: map[string]any{"temperature": 31.5},
	}, base)
	if err != nil || len(events) != 1 {
		t.Fatalf("normalize: %+v %v", events, err)
	}
	got := events[0]
	if got.TenantID != "t1" || got.DeviceID != "d1" || got.Signal != domain.SignalTelemetry || got.EventID == "" || got.Key != "temperature" {
		t.Fatalf("unexpected store input: %+v", got)
	}
}
