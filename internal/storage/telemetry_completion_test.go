package storage

import (
	"errors"
	"testing"
)

func TestTrustedTelemetryCommitResult(t *testing.T) {
	a, b, c := make(chan error, 2), make(chan error, 2), make(chan error, 2)
	first, stale, last := &telemetryBatchItem{commitResult: a}, &telemetryBatchItem{commitResult: b}, &telemetryBatchItem{commitResult: c}
	finishTrustedDeliveries([]*telemetryBatchItem{first, stale, last}, []*telemetryBatchItem{first, last}, nil)
	if len(a) != 1 || len(b) != 1 || len(c) != 1 || <-a != nil || !errors.Is(<-b, errTelemetryRouteFenced) || <-c != nil {
		t.Fatal("wrong partial commit result")
	}
	for _, err := range []error{errors.New("rollback"), &telemetryCommitUnknown{err: errors.New("unknown")}} {
		finishTrustedDeliveries([]*telemetryBatchItem{first}, nil, err)
		if len(a) != 1 || <-a != err {
			t.Fatal("lost storage failure")
		}
	}
}
