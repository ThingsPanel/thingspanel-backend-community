package devicemetadata

import "testing"

func TestCumulativeMetric(t *testing.T) {
	for _, values := range []map[string]string{nil, {"n": "x"}, {"n": "-1"}, {"n": "9007199254740992"}, {"n": "1", "f": "-1"}} {
		if cumulativeMetric(values, "n", "f").Complete {
			t.Fatalf("invalid counter reported complete: %v", values)
		}
	}
	for _, tc := range []struct {
		values  map[string]string
		success int64
	}{{map[string]string{"n": "0"}, 0}, {map[string]string{"n": "10"}, 10}, {map[string]string{"n": "10", "f": "2"}, 8}, {map[string]string{"n": "10", "f": "11"}, 0}} {
		got := cumulativeMetric(tc.values, "n", "f")
		if !got.Complete || *got.Success != tc.success || (*got.Total == 0) != (got.SuccessRate == nil) {
			t.Fatalf("unexpected result for %v", tc.values)
		}
	}
}
