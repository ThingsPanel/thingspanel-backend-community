package store

import (
	"context"
	"encoding/json"

	"encore.app/automation/domain"
)

// ProjectAlarmMisses atomically records distinct, independently evaluated false
// inputs. Return false without committing any receipt if a newer state wins:
// ordinary ingestion must judge that event against the stored sample instead.
func (s *Store) ProjectAlarmMisses(ctx context.Context, events []IngestEvent) (bool, error) {
	if len(events) == 0 {
		return true, nil
	}
	rows := make([][6]any, len(events))
	seen := make(map[[2]string]bool, len(events))
	for i, e := range events {
		if e.Signal != domain.SignalTelemetry || e.TenantID != events[0].TenantID || e.Unit != "" || e.Quality != domain.QualityGood || e.InputClass != "telemetry" || e.CausalHop != 0 || e.CausalRoot != "" || e.GatewayID != "" || len(e.Params) > 0 {
			return false, nil
		}
		k := [2]string{e.DeviceID, e.Key}
		if seen[k] {
			return false, nil
		}
		seen[k] = true
		rows[i] = [6]any{e.EventID, e.DeviceID, e.Key, e.Value, e.ObservedAt, e.Source}
	}
	data, err := json.Marshal(rows)
	if err != nil {
		return false, err
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var ok bool
	err = tx.QueryRowContext(ctx, `
 WITH fresh AS (
 INSERT INTO auto_inbox(event_id,tenant_id,device_id,signal,key,value,quality,observed_at,seq,source,input_class,processed_at)
 SELECT e->>0,$2,e->>1,'telemetry',e->>2,e->3,'good',(e->>4)::timestamptz,nextval('auto_seq'),e->>5,'telemetry',now()
 FROM jsonb_array_elements($1::jsonb) e
 ON CONFLICT(event_id) DO NOTHING RETURNING tenant_id,device_id,signal,key,value,quality,observed_at,seq
 ), projected AS (
 INSERT INTO auto_state(device_id,signal,key,tenant_id,value,quality,observed_at,seq)
 SELECT device_id,signal,key,tenant_id,value,quality,observed_at,seq FROM fresh ORDER BY device_id,key
 ON CONFLICT(device_id,signal,key) DO UPDATE SET value=excluded.value,quality=excluded.quality,
 unit=NULL,observed_at=excluded.observed_at,seq=excluded.seq,updated_at=now()
 WHERE auto_state.tenant_id=excluded.tenant_id AND (auto_state.observed_at,auto_state.seq)<=(excluded.observed_at,excluded.seq)
 RETURNING 1
 )
 SELECT (SELECT count(*) FROM fresh)=(SELECT count(*) FROM projected)
 AND NOT EXISTS(SELECT FROM auto_pending WHERE tenant_id=$2)`, string(data), events[0].TenantID).Scan(&ok)
	if err != nil {
		return false, err
	}
	if !ok {
		return false, tx.Rollback()
	}
	return true, tx.Commit()
}
