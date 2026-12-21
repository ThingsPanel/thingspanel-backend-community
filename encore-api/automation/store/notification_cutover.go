//go:build notification_standalone

package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"encore.app/automation/domain"
	"encore.app/internal/notificationcutover"
)

type PolicyCutoverSummary struct {
	Checked    int      `json:"checked"`
	Revisions  int      `json:"revisions"`
	Reselect   []string `json:"reselect"`
	Applied    bool     `json:"applied"`
	ResultHash string   `json:"result_hash"`
}

func (s *Store) MigratePolicyChoices(ctx context.Context, m notificationcutover.Manifest, apply bool) (PolicyCutoverSummary, error) {
	summary := PolicyCutoverSummary{Reselect: []string{}}
	if apply && !m.Applied {
		return summary, errors.New("apply native publications first")
	}
	tx, err := s.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable, ReadOnly: !apply})
	if err != nil {
		return summary, err
	}
	defer tx.Rollback()
	var pending bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM auto_outbox WHERE tenant_id=$1 AND kind='notification' AND state IN ('pending','dispatched'))`, m.Tenant).Scan(&pending); err != nil {
		return summary, err
	}
	if pending {
		return summary, errors.New("queued events must be reconciled before cutover")
	}
	rows, err := tx.QueryContext(ctx, `SELECT id,name,enabled,version,revision,definition FROM auto_rules WHERE tenant_id=$1 AND deleted_at IS NULL ORDER BY id`, m.Tenant)
	if err != nil {
		return summary, err
	}
	defer rows.Close()
	type update struct {
		rule Rule
		raw  []byte
	}
	var updates []update
	// Bind a dry run to the expected final revisions, including unchanged rules.
	// This also verifies a retry after a lost commit acknowledgement.
	digest := sha256.New()
	encode := json.NewEncoder(digest)
	for rows.Next() {
		var raw []byte
		r := Rule{TenantID: m.Tenant}
		if err = rows.Scan(&r.ID, &r.Name, &r.Enabled, &r.Version, &r.Revision, &raw); err != nil {
			return summary, err
		}
		summary.Checked++
		next, missing, err := m.Rewrite(raw, r.Enabled)
		if err != nil {
			return summary, fmt.Errorf("rule %s: %w", r.ID, err)
		}
		if missing {
			summary.Reselect = append(summary.Reselect, r.ID)
		}
		version, revision := r.Version, r.Revision
		if next != nil {
			if err = json.Unmarshal(next, &r.Definition); err != nil {
				return summary, errors.New("invalid revised definition")
			}
			r.DefinitionHash = domain.DefinitionHash(r.Definition)
			updates = append(updates, update{r, next})
			raw = next
			version++
			revision++
		}
		var definition any
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		if err = decoder.Decode(&definition); err != nil {
			return summary, err
		}
		if err = encode.Encode([]any{r.ID, r.Name, r.Enabled, version, revision, definition}); err != nil {
			return summary, err
		}
	}
	if err = rows.Err(); err != nil {
		return summary, err
	}
	summary.Revisions = len(updates)
	summary.ResultHash = fmt.Sprintf("%x", digest.Sum(nil))
	if !apply {
		return summary, nil
	}
	for _, u := range updates {
		if err = s.writeRuleRevision(ctx, tx, &u.rule, u.rule.Version, u.raw); err != nil {
			return summary, err
		}
	}
	err = tx.Commit()
	summary.Applied = err == nil
	return summary, err
}
