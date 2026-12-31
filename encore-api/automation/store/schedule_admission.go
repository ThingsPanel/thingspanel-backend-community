package store

import (
	"context"
	"database/sql"
)

// The claimant is attached only by the schedule worker. The lease must still
// be current when AdmitRun commits the run and its frozen target snapshot.
type fireClaimKey struct{}
type fireClaim struct {
	owner   string
	attempt int
}

func WithFireClaim(ctx context.Context, owner string, attempt int) context.Context {
	return context.WithValue(ctx, fireClaimKey{}, fireClaim{owner, attempt})
}

func bindFireTx(ctx context.Context, tx *sql.Tx, run *Run) error {
	claim, ok := ctx.Value(fireClaimKey{}).(fireClaim)
	if !ok {
		return nil
	}
	var schedule string
	err := tx.QueryRowContext(ctx, `SELECT s.id FROM auto_schedules s
		JOIN auto_rules r ON r.tenant_id=s.tenant_id AND r.id=s.rule_id
		JOIN auto_schedule_fires f ON f.tenant_id=s.tenant_id AND f.schedule_id=s.id AND f.rule_id=r.id
		WHERE f.id=$1 AND r.tenant_id=$2 AND r.id=$3 AND r.revision=$4 AND r.enabled AND r.deleted_at IS NULL
		AND s.deleted_at IS NULL AND (s.enabled OR s.kind='once') FOR SHARE OF r,s`,
		run.TriggerEventID, run.TenantID, run.RuleID, run.Revision).Scan(&schedule)
	if err != nil {
		return err
	}
	return tx.QueryRowContext(ctx, `UPDATE auto_schedule_fires SET run_id=$1,updated_at=now()
		WHERE id=$2 AND schedule_id=$3 AND lease_owner=$4 AND attempt=$5 AND state='running'
		AND lease_until>clock_timestamp() AND run_id IS NULL RETURNING schedule_id`,
		run.ID, run.TriggerEventID, schedule, claim.owner, claim.attempt).Scan(&schedule)
}

// SettleFire releases only this claimed occurrence. An accepted run keeps the
// occurrence running until the same scanner observes a terminal run status.
// A crash can leave the occurrence unbound. Reattach only its own persisted
// run, never replacing a different binding or another worker's lease.
func (s *Store) SettleFire(ctx context.Context, f *Fire, owner, state, runID, reason string) error {
	var id string
	return s.DB.QueryRowContext(ctx, `UPDATE auto_schedule_fires AS f
		SET state=$1,run_id=NULLIF($8,''),error=NULLIF($2,''),lease_owner=NULL,lease_until=NULL,updated_at=now()
		WHERE id=$3 AND tenant_id=$4 AND rule_id=$5 AND lease_owner=$6 AND attempt=$7
		AND state='running' AND lease_until>clock_timestamp() AND (
			coalesce(f.run_id,'')=$8 OR (f.run_id IS NULL AND EXISTS (
				SELECT 1 FROM auto_runs r WHERE r.id=$8 AND r.tenant_id=f.tenant_id
					AND r.rule_id=f.rule_id AND r.trigger_event_id=f.id
			))
		) RETURNING f.id`,
		state, reason, f.ID, f.TenantID, f.RuleID, owner, f.Attempt, runID).Scan(&id)
}
