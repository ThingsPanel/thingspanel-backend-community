package automationbridge

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestTelemetrySplitsOnlyOnSizeLimit(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusNotImplemented, http.StatusRequestEntityTooLarge} {
		var singles atomic.Int64
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/internal/automation/telemetry-batch":
				w.WriteHeader(status)
			case "/internal/automation/uplink":
				singles.Add(1)
				_, _ = w.Write([]byte("{\"class\":\"telemetry\",\"accepted\":1}"))
			default:
				t.Errorf("unexpected route %s", r.URL.Path)
			}
		}))
		client := &Client{url: server.URL, http: server.Client(), token: "test", deployment: "deployment"}
		err := client.DeliverTelemetry(context.Background(), []Uplink{{TenantID: "t", Class: "telemetry", MessageID: "m"}})
		server.Close()
		if status == http.StatusRequestEntityTooLarge {
			if err != nil || singles.Load() != 1 {
				t.Fatalf("oversize delivery: %v, singles %d", err, singles.Load())
			}
		} else if err == nil || singles.Load() != 0 {
			t.Fatalf("HTTP %d unexpectedly retried as a single write", status)
		}
	}
}

func TestDeliverTelemetryRejectsPartialReceiptAndMixedTenant(t *testing.T) {
	var calls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get(TenantHeader) != "t1" || r.Header.Get(DeploymentHeader) != "deployment" {
			t.Error("missing trusted owner scope")
		}
		_, _ = w.Write([]byte(`{"messages":1}`))
	}))
	defer server.Close()
	client := &Client{url: server.URL, http: server.Client(), token: "test", deployment: "deployment"}
	batch := []Uplink{{TenantID: "t1", Class: "status"}, {TenantID: "t2", Class: "telemetry"}}
	if client.DeliverTelemetry(context.Background(), batch) == nil || calls.Load() != 0 {
		t.Fatal("mixed batch was transmitted")
	}
	batch[1].TenantID = "t1"
	if client.DeliverTelemetry(context.Background(), batch) == nil {
		t.Fatal("partial receipt treated as complete")
	}
	if err := client.DeliverTelemetry(context.Background(), batch[:1]); err != nil {
		t.Fatal(err)
	}
}
