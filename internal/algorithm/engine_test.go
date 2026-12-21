package algorithm

import (
	"math"
	"testing"
)

func TestWindowCalculations(t *testing.T) {
	for _, c := range []struct {
		id   string
		xs   []float64
		want float64
	}{
		{"trend", []float64{5, 3, 1}, -1}, {"moving-average", []float64{1, 2, 6}, 3},
		{"anomaly", []float64{3, 3, 3}, 0}, {"anomaly", []float64{3, 3, 4}, 1},
		{"anomaly", []float64{1, 3, 5}, 0}, {"anomaly", []float64{1, 3, 6}, 1},
	} {
		got, err := Evaluate(c.id, c.xs)
		if err != nil || got != c.want {
			t.Errorf("%v: %v %v", c, got, err)
		}
	}
	for _, id := range []string{"unknown", "predictive-maintenance"} {
		if _, err := Evaluate(id, []float64{1, 2, 3}); err == nil {
			t.Fatal(id)
		}
	}
	for _, xs := range [][]float64{{1, 2}, {0, 0, math.NaN()}, make([]float64, 101)} {
		if _, err := Evaluate("trend", xs); err == nil {
			t.Fatal(xs)
		}
	}
}
