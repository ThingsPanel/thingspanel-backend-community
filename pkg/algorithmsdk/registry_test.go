package algorithmsdk_test

import (
	sdk "project/pkg/algorithmsdk"
	"testing"
)

func TestCustomAlgorithm(t *testing.T) {
	a := sdk.Algorithm{ID: "sample-delta", Name: "变化量", Version: "1.0.0"}
	fn := func(x []float64) (float64, error) { v := x[len(x)-1] - x[0]; x[0] = 0; return v, nil }
	if err := sdk.Register(a, fn); err != nil {
		t.Fatal(err)
	}
	if sdk.Register(a, fn) == nil {
		t.Fatal("duplicate accepted")
	}
	samples := []float64{1, 5, 8}
	if got, err := sdk.Evaluate(a.ID, samples); err != nil || got != 7 || samples[0] != 1 {
		t.Fatal(got, err, samples)
	}
	list := sdk.Catalog()
	list[0].Installed = true
	if sdk.Catalog()[0].Installed {
		t.Fatal("mutated global catalog")
	}
}
