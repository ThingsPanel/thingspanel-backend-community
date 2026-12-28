package storage

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestAlternateProjections(t *testing.T) {
	var calls string
	var busy bool
	step := func(queue string) projectionStep {
		return func(*gorm.DB) (bool, error) {
			calls += queue
			return busy, nil
		}
	}
	poll := alternateProjections(step("F"), step("H"))
	for _, want := range []string{"FH", "HF", "F", "H"} {
		calls, busy = "", len(want) == 1
		if found, err := poll(nil); found != busy || err != nil || calls != want {
			t.Fatalf("got %q, found=%t err=%v, want %q", calls, found, err, want)
		}
	}
}

func TestProjectionIdleWakeAndDrain(t *testing.T) {
	// Only exercise the worker loop. No database or network connection is used.
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: &sql.DB{}}), &gorm.Config{DisableAutomaticPing: true})
	if err != nil {
		t.Fatal(err)
	}
	w := newTelemetryWriter(db, telemetryTestLogger{}, Config{}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var calls int
	var start, wake, retry time.Time
	w.runProjection(ctx, false, w.historyWake, func(*gorm.DB) (bool, error) {
		calls++
		switch calls {
		case 1:
			start = time.Now()
		case 6:
			// Signal between the final empty read and the wait. Even a burst must not block.
			if time.Since(start) < 700*time.Millisecond {
				t.Fatal("empty queue still being polled at a fixed short interval")
			}
			wake = time.Now()
			signalProjection(w.historyWake)
		case 7, 8, 9:
			return true, nil
		case 10:
			if time.Since(wake) >= 300*time.Millisecond {
				t.Fatal("commit hint failed to interrupt idle delay or backlog stalled")
			}
			retry = time.Now()
			for i := 0; i < 10; i++ {
				signalProjection(w.historyWake)
			}
			return false, errors.New("temporary database failure")
		case 11:
			if time.Since(retry) < 950*time.Millisecond {
				t.Fatal("wake bypassed retry delay")
			}
			close(w.stopCh)
		default:
			if calls > 11 {
				t.Fatal("worker continued after stop")
			}
		}
		return false, nil
	})
	if calls != 11 || ctx.Err() != nil {
		t.Fatalf("calls=%d context=%v", calls, ctx.Err())
	}
}
