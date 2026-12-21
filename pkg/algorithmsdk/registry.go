// Package algorithmsdk registers trusted, compiled-in telemetry algorithms at startup.
package algorithmsdk

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"sync"
)

type Algorithm struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Version     string `json:"version"`
	Installed   bool   `json:"installed"`
	Enterprise  bool   `json:"enterprise"`
}
type Calculator func(samples []float64) (float64, error)

var idPattern = regexp.MustCompile("^[a-z][a-z0-9-]{1,47}$")
var registry = struct {
	sync.RWMutex
	items       []Algorithm
	calculators map[string]Calculator
}{calculators: make(map[string]Calculator)}

// Register must be called once per ID. Enterprise entries are display only.
func Register(a Algorithm, calculate Calculator) error {
	if !idPattern.MatchString(a.ID) || a.Name == "" || a.Version == "" || a.Installed || a.Enterprise != (calculate == nil) {
		return errors.New("invalid algorithm registration")
	}
	registry.Lock()
	defer registry.Unlock()
	if _, exists := registry.calculators[a.ID]; exists {
		return fmt.Errorf("duplicate algorithm %s", a.ID)
	}
	registry.items = append(registry.items, a)
	registry.calculators[a.ID] = calculate
	return nil
}
func Catalog() []Algorithm {
	registry.RLock()
	defer registry.RUnlock()
	return append([]Algorithm(nil), registry.items...)
}
func Evaluate(id string, samples []float64) (value float64, err error) {
	registry.RLock()
	fn := registry.calculators[id]
	registry.RUnlock()
	if fn == nil {
		return 0, errors.New("algorithm unavailable")
	}
	if len(samples) < 3 || len(samples) > 100 {
		return 0, errors.New("window must contain 3 to 100 samples")
	}
	for _, v := range samples {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, errors.New("invalid sample")
		}
	}
	defer func() {
		if recover() != nil {
			value = 0
			err = errors.New("algorithm failed")
		}
	}()
	value, err = fn(append([]float64(nil), samples...))
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return 0, errors.New("non-finite result")
	}
	return
}
