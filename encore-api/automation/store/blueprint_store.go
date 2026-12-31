package store

import (
	"context"
	"database/sql"

	"github.com/ThingsPanel/thingspanel-common-components/pkg/sceneautomation/storage"
)

type BlueprintInstance = storage.BlueprintInstance

func (s *Store) SaveBlueprintInstance(ctx context.Context, tx *sql.Tx, in *BlueprintInstance) error {
	return s.sceneStorage().SaveBlueprintInstance(ctx, tx, in)
}

func (s *Store) GetBlueprintInstance(ctx context.Context, tenantID, ruleID string) (*BlueprintInstance, error) {
	return s.sceneStorage().GetBlueprintInstance(ctx, tenantID, ruleID)
}

func (s *Store) ListBlueprintInstancesByKey(ctx context.Context, tenantID, key string) ([]*BlueprintInstance, error) {
	return s.sceneStorage().ListBlueprintInstancesByKey(ctx, tenantID, key)
}

// CreateRuleWithOrigin creates a rule and records where it came from in one
// transaction. A rule without its origin would be a template instance nobody can
// upgrade; an origin without its rule would point at nothing.
func (s *Store) CreateRuleWithOrigin(ctx context.Context, r *Rule, origin *BlueprintInstance) error {
	return s.WithTx(ctx, func(tx *sql.Tx) error {
		if err := s.createRuleTx(ctx, tx, r); err != nil {
			return err
		}
		return s.SaveBlueprintInstance(ctx, tx, origin)
	})
}

// UpgradeRuleWithOrigin publishes a new revision and re-pins the origin in one
// transaction, so "the rule runs v2" and "the instance says v2" cannot disagree.
func (s *Store) UpgradeRuleWithOrigin(ctx context.Context, r *Rule, expectedVersion int, origin *BlueprintInstance) error {
	return s.WithTx(ctx, func(tx *sql.Tx) error {
		if err := s.updateRuleTx(ctx, tx, r, expectedVersion); err != nil {
			return err
		}
		return s.SaveBlueprintInstance(ctx, tx, origin)
	})
}
