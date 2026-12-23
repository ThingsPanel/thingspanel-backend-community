package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"encore.app/automation/domain"
)

type definitionSnapshot struct {
	tenant, stamp string
	defs          []domain.Definition
}

// ActiveDefinitions is a fresh subscription snapshot for one owner delivery.
// Bound parameters only substitute condition values, not signal addresses.
func (s *Store) ActiveDefinitions(ctx context.Context, tenant string) ([]domain.Definition, error) {
	// One immutable cache entry. Compare the entire enabled row identity list,
	// including updates from outside the rule API. Read the bodies in exactly
	// the same snapshot on a miss, never reuse a timed or stale subscription.
	tx, err := s.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var stamp string
	if err = tx.QueryRowContext(ctx, `SELECT coalesce(string_agg(ROW(id,xmin,ctid,revision,definition_hash)::text,',' ORDER BY id),'')
 FROM auto_rules WHERE tenant_id=$1 AND enabled AND deleted_at IS NULL`, tenant).Scan(&stamp); err != nil {
		return nil, err
	}
	if prev := s.subscriptions.Load(); prev != nil && prev.tenant == tenant && prev.stamp == stamp {
		return prev.defs, nil
	}
	rows, err := tx.QueryContext(ctx, "SELECT definition FROM auto_rules WHERE tenant_id=$1 AND enabled AND deleted_at IS NULL", tenant)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var defs []domain.Definition
	for rows.Next() {
		var b []byte
		var d domain.Definition
		if err = rows.Scan(&b); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(b, &d); err != nil {
			return nil, err
		}
		defs = append(defs, d)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	s.subscriptions.Store(&definitionSnapshot{tenant, stamp, defs})
	return defs, nil
}

// ProjectUnsubscribed stores every point and its projection atomically. Only
// newly inserted receipts may advance state, including on partial batch retry.
func (s *Store) ProjectUnsubscribed(ctx context.Context, events []IngestEvent, coalesce time.Duration) error {
	if len(events) == 0 {
		return nil
	}
	// Keep only persisted fields on the wire. Positional JSON arrays avoid
	// encoding and indexing the same object keys for every individual point.
	rows := make([][10]any, len(events))
	hasStatus := false
	for i := range events {
		e := &events[i]
		hasStatus = hasStatus || e.Signal == domain.SignalStatus
		rows[i] = [10]any{e.EventID, e.TenantID, e.DeviceID, e.Signal, e.Key,
			e.Value, e.Quality, e.ObservedAt, e.Source, e.InputClass}
	}
	body, err := json.Marshal(rows)
	if err != nil {
		return err
	}
	const insert = `
 WITH fresh AS (
 INSERT INTO auto_inbox(event_id,tenant_id,device_id,signal,key,value,quality,observed_at,seq,source,input_class,processed_at)
 SELECT e->>0,e->>1,e->>2,e->>3,e->>4,e->5,coalesce(nullif(e->>6,''),'good'),
 (e->>7)::timestamptz,nextval('auto_seq'),e->>8,e->>9,now()
 FROM jsonb_array_elements($1::jsonb) WITH ORDINALITY AS samples(e,pos) ORDER BY pos
 ON CONFLICT(event_id) DO NOTHING RETURNING tenant_id,device_id,signal,key,value,quality,observed_at,seq`
	const statuses = `,event_id
 ), previous AS (
 SELECT f.*,lag(f.value) OVER win AS prior,lag(f.observed_at) OVER win AS prior_at
 FROM fresh f WHERE f.signal='status' WINDOW win AS (PARTITION BY f.tenant_id,f.device_id,f.key ORDER BY f.seq)
 ), repeated AS (
 INSERT INTO auto_events(id,tenant_id,kind,subject,payload,seq)
 SELECT gen_random_uuid()::text,f.tenant_id,'ingress.duplicate_state',f.device_id,
 jsonb_build_object('device_id',f.device_id,'event_id',f.event_id,'key',f.key,'value',f.value,
 'previous_observed_at',coalesce(f.prior_at,s.observed_at),'reason','state_unchanged_within_coalesce_window','window',$3::text),nextval('auto_seq')
 FROM previous f LEFT JOIN auto_state s ON s.tenant_id=f.tenant_id AND s.device_id=f.device_id AND s.signal=f.signal AND s.key=f.key
 WHERE coalesce(f.prior,s.value)=f.value AND coalesce(f.prior_at,s.observed_at)>now()-$2::float8*interval '1 second'`
	const project = `
 )
 INSERT INTO auto_state(device_id,signal,key,tenant_id,value,quality,observed_at,seq)
 SELECT DISTINCT ON(device_id,signal,key) device_id,signal,key,tenant_id,value,quality,observed_at,seq
 FROM fresh ORDER BY device_id,signal,key,observed_at DESC,seq DESC
 ON CONFLICT(device_id,signal,key) DO UPDATE SET value=excluded.value,quality=excluded.quality,
 unit=NULL,observed_at=excluded.observed_at,seq=excluded.seq,updated_at=now()
 WHERE auto_state.tenant_id=excluded.tenant_id AND (auto_state.observed_at,auto_state.seq)<=(excluded.observed_at,excluded.seq)`
	// The usual telemetry-only batch can stream fresh directly to the
	// projection without a second scan or the status window and join.
	if hasStatus {
		_, err = s.DB.ExecContext(ctx, insert+statuses+project, string(body), coalesce.Seconds(), coalesce.String())
	} else {
		_, err = s.DB.ExecContext(ctx, insert+project, string(body))
	}
	return err
}
