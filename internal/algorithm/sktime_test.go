package algorithm

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSktimeWorker(t *testing.T) {
	xs := []float64{10, 12, 14}
	if _, err := localForecast(filepath.Join(t.TempDir(), "missing.sock"))(xs); err == nil {
		t.Fatal("missing worker yielded a prediction")
	}
	if os.Getenv("TP_SKTIME_SOCKET") == "" {
		return
	}
	got, err := Evaluate("sktime-drift", xs)
	if err != nil || got != 16 {
		t.Fatal(got, err)
	}
}
