package store

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/ThingsPanel/thingspanel-common-components/pkg/alarmnotification/episodes"
)

type AlarmIntake = episodes.AlarmIntake

func (s *Store) ReserveAlarmIntake(ctx context.Context, in *AlarmIntake) (*AlarmIntake, bool, error) {
	return s.episodesStore().ReserveAlarmIntake(ctx, in, s.execOnce)
}

func (s *Store) AlarmIntake(ctx context.Context, tenantID, policyKey, actionID string) (*AlarmIntake, error) {
	return s.episodesStore().AlarmIntake(ctx, tenantID, policyKey, actionID)
}

func (s *Store) FinishAlarmIntake(ctx context.Context, tx *sql.Tx, tenantID, policyKey, actionID,
	outcome, reasonCode, episodeID, transitionID string) error {
	return s.episodesStore().FinishAlarmIntake(ctx, tx, tenantID, policyKey, actionID, outcome, reasonCode, episodeID, transitionID)
}

func (s *Store) ReleaseAlarmIntake(ctx context.Context, tenantID, policyKey, actionID string) error {
	return s.episodesStore().ReleaseAlarmIntake(ctx, tenantID, policyKey, actionID)
}

// UnrelayedAlarmEvents returns published alarm transitions that have not yet been
// turned into an alarm signal for the rule engine.
//
// The relay reads the event exit, not the alarm table: the point of the outbox is
// that a transition is announced exactly once, in order, with its identity
// attached. Polling alarm_episodes instead would make "did this already fire"
// depend on comparing timestamps.
func (s *Store) UnrelayedAlarmEvents(ctx context.Context, limit int) ([]*EventRecord, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.query(ctx, nil, `
        SELECT id, tenant_id, kind, subject, payload, seq, created_at
          FROM auto_events
         WHERE relayed_at IS NULL AND kind LIKE 'alarm.%'
         ORDER BY seq
         LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*EventRecord
	for rows.Next() {
		var e EventRecord
		var payload []byte
		if err := rows.Scan(&e.ID, &e.TenantID, &e.Kind, &e.Subject, &payload, &e.Seq, &e.CreatedAt); err != nil {
			return nil, err
		}
		e.Payload = json.RawMessage(payload)
		out = append(out, &e)
	}
	return out, rows.Err()
}

// MarkEventRelayed moves the relay cursor past one event.
func (s *Store) MarkEventRelayed(ctx context.Context, tx *sql.Tx, id string) error {
	_, err := s.exec(ctx, tx, `UPDATE auto_events SET relayed_at=now() WHERE id=$1 AND relayed_at IS NULL`, id)
	return err
}
