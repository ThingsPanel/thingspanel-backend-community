//go:build notification_standalone

package notification

import (
	"context"
	"database/sql"
	"errors"

	"encore.app/internal/notificationcutover"
)

// SeedPolicies is offline only. Unlike a UI publish it may select an older,
// still-live revision behind a newer draft. Never infer it from the draft.
func (s *Store) SeedPolicies(ctx context.Context, m *notificationcutover.Manifest, apply bool) error {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable, ReadOnly: !apply})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,742190644))`, m.Tenant); err != nil {
		return err
	}
	var count, defaults int
	if err = tx.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM notification_policy_publications WHERE tenant_id=$1),(SELECT count(*) FROM notification_policy_defaults WHERE tenant_id=$1)`, m.Tenant).Scan(&count, &defaults); err != nil {
		return err
	}
	if count != 0 || defaults != 0 {
		return errors.New("tenant already has native policy history")
	}
	for i, r := range m.Routes {
		var matches bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM notification_source_group_revisions WHERE source_deployment_id=$1 AND tenant_id=$2 AND legacy_group_id=$3 AND notification_group_id=$4 AND group_revision=$5)`, m.Deployment, m.Tenant, r.Alias, r.Policy, r.Revision).Scan(&matches); err != nil {
			return err
		}
		if !matches {
			return errors.New("published revision does not match the deployment projection")
		}
		purpose, err := s.publicationPurpose(ctx, tx, m.Tenant, r.Policy, r.Revision)
		if err != nil {
			return err
		}
		m.Routes[i].Purpose = purpose
		if apply {
			if _, err = tx.ExecContext(ctx, `INSERT INTO notification_policy_publications(tenant_id,group_id,version,group_revision,published,event_type) VALUES($1,$2,1,$3,true,$4)`, m.Tenant, r.Policy, r.Revision, purpose); err != nil {
				return err
			}
		}
	}
	if err = m.Validate(m.Deployment, m.Tenant); err != nil {
		return err
	}
	if !apply {
		return nil
	}
	if m.Default != "" {
		if _, err = tx.ExecContext(ctx, `INSERT INTO notification_policy_defaults(tenant_id,version,group_id) VALUES($1,1,$2)`, m.Tenant, m.Default); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	m.Applied = true
	return nil
}
