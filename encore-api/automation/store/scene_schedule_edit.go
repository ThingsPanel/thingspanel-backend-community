package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	scene "github.com/ThingsPanel/thingspanel-common-components/pkg/sceneautomation"
)

// Rule writes and cancellation must share the rule lock used by bindFireTx.
func (s *Store) cancelRuleFiresTx(ctx context.Context, tx *sql.Tx, tenant, rule string) error {
	if s.MySQL {
		return nil
	}
	return scene.CancelRuleFiresTx(ctx, tx, tenant, rule)
}

func (s *Store) changeRuleState(ctx context.Context, tenant, rule string, cancel bool, missing error, query string, args ...any) error {
	return s.WithTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, query, args...)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return missing
		}
		if cancel {
			return s.cancelRuleFiresTx(ctx, tx, tenant, rule)
		}
		return nil
	})
}

// CancelScheduleFiresTx runs after locking this schedule. Admission takes a
// shared lock on the same row and records run_id in the run transaction.
func CancelScheduleFiresTx(ctx context.Context, tx *sql.Tx, tenant, id, rule string) error {
	_, err := tx.ExecContext(ctx, `UPDATE auto_schedule_fires SET state='skipped',error='计划已修改或停用',
		lease_owner=NULL,lease_until=NULL,updated_at=now()
		WHERE tenant_id=$1 AND schedule_id=$2 AND rule_id=$3 AND state IN ('claimed','running') AND run_id IS NULL`, tenant, id, rule)
	return err
}

// ReviseSchedule edits a PostgreSQL schedule under the same locks used by
// materialization. Without replacement, enable the stored specification.
// Deletion is a single soft delete with cancellation in that transaction.
func (s *Store) ReviseSchedule(ctx context.Context, tenant, id string, replacement *scene.ScheduleRequest, remove bool, access scene.ScheduleAccess) (*Schedule, error) {
	if s.MySQL || access == nil || tenant == "" || id == "" {
		return nil, scene.ErrScheduleDenied
	}
	var result *Schedule
	err := s.WithTx(ctx, func(tx *sql.Tx) error {
		current, err := scanSchedule(tx.QueryRowContext(ctx, `SELECT `+prefixed(scheduleColumns, "s")+`
			FROM auto_rules r JOIN auto_schedules s ON r.id=s.rule_id AND r.tenant_id=s.tenant_id
			WHERE s.tenant_id=$1 AND s.id=$2 AND s.deleted_at IS NULL AND r.deleted_at IS NULL
			AND r.kind IN ('scene','automation') FOR SHARE OF r FOR UPDATE OF s`, tenant, id))
		if errors.Is(err, ErrNotFound) {
			return scene.ErrScheduleDenied
		}
		if err != nil {
			return err
		}
		ok, err := access(ctx, tx, tenant, current.RuleID, scene.EditSchedules)
		if err != nil {
			return err
		}
		if !ok {
			return scene.ErrScheduleDenied
		}
		if remove {
			_, err = tx.ExecContext(ctx, `UPDATE auto_schedules SET deleted_at=now(),enabled=false,next_fire_at=NULL,
				lease_owner=NULL,lease_until=NULL,updated_at=now() WHERE tenant_id=$1 AND id=$2`, tenant, id)
			if err != nil {
				return err
			}
			return CancelScheduleFiresTx(ctx, tx, tenant, id, current.RuleID)
		}
		enabled := true
		if replacement != nil {
			current.Kind, current.Cron, current.Timezone = string(replacement.Kind), replacement.Cron, replacement.Timezone
			current.RunAt, current.MisfirePolicy = replacement.RunAt, string(replacement.MisfirePolicy)
			enabled = current.Enabled
			if replacement.Enabled != nil {
				enabled = *replacement.Enabled
			}
		} else if current.Enabled {
			// A repeated enable cannot postpone or consume a due occurrence.
			result = current
			return nil
		}
		spec := scene.ScheduleSpec{Kind: scene.ScheduleKind(current.Kind), Cron: current.Cron, Timezone: current.Timezone, Misfire: scene.MisfirePolicy(current.MisfirePolicy)}
		if current.RunAt != nil {
			spec.RunAt = current.RunAt.UTC().Truncate(time.Microsecond)
		}
		var now time.Time
		if err = tx.QueryRowContext(ctx, "SELECT clock_timestamp()").Scan(&now); err != nil {
			return err
		}
		next, err := spec.NextAfter(now)
		if err != nil {
			return fmt.Errorf("%w: %v", scene.ErrInvalidSchedule, err)
		}
		var due, runAt *time.Time
		if enabled {
			if next.IsZero() {
				return fmt.Errorf("%w: 单次定时的执行时刻必须晚于当前时间", scene.ErrInvalidSchedule)
			}
			due = &next
		}
		if spec.Kind == scene.ScheduleOnce {
			runAt = &spec.RunAt
		}
		result, err = scanSchedule(tx.QueryRowContext(ctx, `UPDATE auto_schedules SET kind=$3,cron_expr=$4,
			timezone=$5,run_at=$6,misfire_policy=$7,enabled=$8,next_fire_at=$9,
			lease_owner=NULL,lease_until=NULL,updated_at=now()
			WHERE tenant_id=$1 AND id=$2 RETURNING `+scheduleColumns, tenant, id,
			spec.Kind, spec.Cron, spec.Timezone, runAt, spec.Misfire, enabled, due))
		if err != nil {
			return err
		}
		return CancelScheduleFiresTx(ctx, tx, tenant, id, current.RuleID)
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
