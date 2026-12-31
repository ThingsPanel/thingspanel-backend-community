package store

import (
	"context"
	"database/sql"
	"time"

	"github.com/ThingsPanel/thingspanel-common-components/pkg/sceneautomation/storage"
)

type RunTimer = storage.RunTimer

func (s *Store) sceneStorage() storage.Store {
	return storage.Store{DB: s.DB, MySQL: s.MySQL, WithTx: s.WithTx, NotFound: ErrNotFound, DuplicateKey: isDuplicateKey}
}

func (s *Store) ScheduleRunTimer(ctx context.Context, tx *sql.Tx, runID string, pc int, dueAt time.Time) error {
	return s.sceneStorage().ScheduleRunTimer(ctx, tx, runID, pc, dueAt)
}

func (s *Store) DueRunTimers(ctx context.Context, now time.Time, limit int) ([]*RunTimer, error) {
	return s.sceneStorage().DueRunTimers(ctx, now, limit)
}

func (s *Store) CancelRunTimers(ctx context.Context, runID string) error {
	return s.sceneStorage().CancelRunTimers(ctx, runID)
}

func (s *Store) RunStatus(ctx context.Context, runID string) (string, error) {
	return s.sceneStorage().RunStatus(ctx, runID)
}
