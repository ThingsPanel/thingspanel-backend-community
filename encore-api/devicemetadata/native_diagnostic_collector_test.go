package devicemetadata

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestCollectorDiagnosticsWindowAndLimit(t *testing.T) {
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	q := nativeDiagnosticsQuery{from: from, to: from.Add(3 * time.Second), limit: 2}
	d := NativeDeviceDiagnostic{DeviceID: "fixture", RecentFailures: []NativeDiagnosticFailure{{ID: "command", Timestamp: rfc3339Millis(from.Add(time.Second))}}}
	rows := []string{
		`{"timestamp":"2026-01-01T00:00:03Z","direction":"uplink","stage":"adapter"}`,
		`{"timestamp":"2026-01-01T00:00:02Z","direction":"downlink","stage":"encode","error":"private-text"}`,
		`{"timestamp":"2026-01-01T00:00:02Z","direction":"uplink","stage":"encode"}`,
		`{"timestamp":"2026-01-01T00:00:00Z","direction":"uplink","stage":"processor"}`,
		`bad`,
	}
	mergeCollectorFailures(&d, q, rows)
	b, _ := json.Marshal(d)
	if len(d.RecentFailures) != 2 || d.RecentFailures[0].Code != "DOWNLINK_ENCODING_FAILED" || d.RecentFailures[1].ID != "command" || !d.RecentFailuresTruncated || strings.Contains(string(b), "private-text") {
		t.Fatalf("wrong merged failures: %s", b)
	}
	q.limit = 10
	again := NativeDeviceDiagnostic{DeviceID: d.DeviceID}
	mergeCollectorFailures(&again, q, rows)
	if len(again.RecentFailures) != 2 || again.RecentFailuresTruncated || again.RecentFailures[1].Code != "UPLINK_PROCESSING_FAILED" || again.RecentFailures[0].ID != d.RecentFailures[0].ID {
		t.Fatalf("wrong window or unstable id: %+v", again)
	}
}
