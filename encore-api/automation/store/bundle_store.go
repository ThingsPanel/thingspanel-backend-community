package store

import (
	"context"
	"database/sql"
	"errors"

	"github.com/ThingsPanel/thingspanel-common-components/pkg/sceneautomation/storage"
)

type BundleImport = storage.BundleImport

const (
	BundleStaged     = storage.BundleStaged
	BundleActivating = storage.BundleActivating
	BundleActivated  = storage.BundleActivated
	BundleFailed     = storage.BundleFailed
)

func (s *Store) StageBundleImport(ctx context.Context, b *BundleImport) (stored *BundleImport, created bool, err error) {
	return s.sceneStorage().StageBundleImport(ctx, b)
}

func (s *Store) GetBundleImportByIdentity(ctx context.Context, tenantID, bundleKey, version, hash string) (*BundleImport, error) {
	return s.sceneStorage().GetBundleImportByIdentity(ctx, tenantID, bundleKey, version, hash)
}

func (s *Store) GetBundleImport(ctx context.Context, tenantID, id string) (*BundleImport, error) {
	return s.sceneStorage().GetBundleImport(ctx, tenantID, id)
}

func (s *Store) ListBundleImports(ctx context.Context, tenantID string, limit int) ([]*BundleImport, error) {
	return s.sceneStorage().ListBundleImports(ctx, tenantID, limit)
}

func (s *Store) MarkBundleImport(ctx context.Context, tenantID, id, status string,
	createdRules map[string]string, reasonCode, reasonMsg string, report []byte) error {
	return s.sceneStorage().MarkBundleImport(ctx, tenantID, id, status, createdRules, reasonCode, reasonMsg, report)
}

// RuleByResourceKey finds the rule a package created earlier.
//
// Soft-deleted rules are excluded: if an operator deleted an imported rule, the
// next import creates a fresh one instead of silently resurrecting the deleted
// row, because "I deleted this" is an instruction, not a gap.
func (s *Store) RuleByResourceKey(ctx context.Context, tenantID, key string) (*Rule, error) {
	row := s.DB.QueryRowContext(ctx, `
        SELECT `+ruleColumns+` FROM auto_rules
         WHERE tenant_id=$1 AND resource_key=$2 AND deleted_at IS NULL`, tenantID, key)
	r, err := scanRule(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return r, err
}

// RulesByResourceKeys resolves a batch of keys in one query.
//
// Import planning looks up every rule in the package; doing that one row at a
// time is the difference between one round trip and two hundred.
func (s *Store) RulesByResourceKeys(ctx context.Context, tenantID string, keys []string) (map[string]*Rule, error) {
	out := map[string]*Rule{}
	if len(keys) == 0 {
		return out, nil
	}
	marks, args := placeholders([]any{tenantID}, keys)
	rows, err := s.DB.QueryContext(ctx, `
        SELECT `+ruleColumns+` FROM auto_rules
         WHERE tenant_id=$1 AND deleted_at IS NULL AND resource_key IN (`+marks+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		r, err := scanRule(rows)
		if err != nil {
			return nil, err
		}
		out[r.ResourceKey] = r
	}
	return out, rows.Err()
}

// jsonOrNull marshals an optional map, returning nil for an empty one so the
// column stays NULL rather than storing "{}" that means nothing.
