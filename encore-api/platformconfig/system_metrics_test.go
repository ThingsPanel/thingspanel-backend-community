package platformconfig

import (
	"testing"
	"time"
)

func TestSystemMetricsSamples(t *testing.T) {
	s := new(systemSamples)
	now := time.Now()
	if _, ok := s.snapshot(now, 0); ok {
		t.Fatal("unmeasured sample")
	}
	for i := 0; i <= 24*60*4; i++ {
		s.record(systemPoint{Timestamp: now.Add(-24*time.Hour + time.Duration(i)*15*time.Second), CPU: float64(i), Memory: 13, Disk: 5})
	}
	for raw, n := range map[string]int{"": 288, "bad": 288, "0": 12, "-2": 12, "3": 36, "80": 288} {
		result, ok := s.snapshot(now, metricsWindow(raw))
		points := result.([]systemPoint)
		if !ok || len(points) != n || !points[n-1].Timestamp.Equal(now) {
			t.Fatalf("%q got %d", raw, len(points))
		}
	}
	if metricsWindow("80") != 72*time.Hour {
		t.Fatal("hours upper bound")
	}
	data, ok := s.snapshot(now, 0)
	if !ok || data.(map[string]any)["memory_usage"] != float64(13) {
		t.Fatal(data)
	}
	if _, ok = s.snapshot(now.Add(time.Minute), 0); ok {
		t.Fatal("stale sample")
	}
}
