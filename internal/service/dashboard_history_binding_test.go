package service

import (
	"strings"
	"testing"
)

func TestResolveHistoryChartBindings(t *testing.T) {
	raw := []byte(`[{"type":"chart/realtime-history-curve","props":{"config":{"data":{"deviceBinding":{"$deviceBinding":"station"},"metricKeys":["temperature"]}}}}]`)
	if _, err := resolveHistoryChartBindings(raw, nil); err == nil {
		t.Fatal("unbound curve accepted")
	}
	out, err := resolveHistoryChartBindings(raw, map[string]string{"station": "bound"})
	if err != nil || !strings.Contains(string(out), `"deviceId":"bound"`) || strings.Contains(string(out), "deviceBinding") || !strings.Contains(string(out), "temperature") {
		t.Fatalf("%s %v", out, err)
	}
}
