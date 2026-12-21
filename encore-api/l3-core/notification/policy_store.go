package notification

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"encore.app/l3-core/notification/contract"
)

type policyPublication struct {
	ID                string `json:"nativeGroupId"`
	Name              string `json:"name"`
	Revision          int64  `json:"groupRevision"`
	Version           int64  `json:"routeVersion"`
	EventType         string `json:"eventType,omitempty"`
	Published         bool   `json:"published"`
	Ready             bool   `json:"ready"`
	Status            string `json:"status"`
	EffectiveRevision int64  `json:"effectiveGroupRevision"`
}

type policyDirectory struct {
	Version   int64               `json:"version"`
	Selected  *policyPublication  `json:"selected"`
	Available []policyPublication `json:"availablePolicies"`
}

type publicationChange struct {
	Operation string `json:"operation"`
	ID        string `json:"nativeGroupId"`
	Revision  int64  `json:"groupRevision,omitempty"`
	Expected  int64  `json:"expectedRouteVersion"`
}

type defaultChange struct {
	ID       string `json:"nativeGroupId"`
	Expected int64  `json:"expectedVersion"`
}

// The default and its publication must come from the same database snapshot.
// A selected but stopped policy stays visible so the operator can repair it.
func readPolicies(ctx context.Context, db groupRevisionReader, tenant, id string, version int64) (policyDirectory, policyPublication, error) {
	d := policyDirectory{Available: []policyPublication{}}
	target := policyPublication{ID: id, Status: "unpublished"}
	rows, err := db.QueryContext(ctx, `
        WITH latest AS (
            SELECT DISTINCT ON (group_id) group_id,version,group_revision,published,event_type
            FROM notification_policy_publications
            WHERE tenant_id=$1 AND (($2='' AND group_id NOT LIKE $4) OR group_id=$2) AND ($3::bigint=0 OR version=$3)
            ORDER BY group_id,version DESC
        ), choice AS (
            SELECT version,group_id FROM notification_policy_defaults WHERE tenant_id=$1 ORDER BY version DESC LIMIT 1
        )
        SELECT COALESCE(d.version,0),COALESCE(d.group_id,''),COALESCE(l.group_id,''),COALESCE(l.version,0),
               COALESCE(l.group_revision,0),COALESCE(l.event_type,''),COALESCE(l.published,false),
               COALESCE(g.name,''),COALESCE(g.enabled AND r.group_id IS NOT NULL,false)
        FROM (SELECT 1) seed LEFT JOIN choice d ON true LEFT JOIN latest l ON true
        LEFT JOIN notification_group_revisions g ON g.tenant_id=$1 AND g.group_id=l.group_id AND g.revision=l.group_revision
        LEFT JOIN notification_policy_ready_revisions r ON r.tenant_id=$1 AND r.group_id=l.group_id AND r.group_revision=l.group_revision
        ORDER BY g.name,l.group_id`, tenant, id, version, rulePolicyPrefix+"%")
	if err != nil {
		return d, target, classifyStoreError(err)
	}
	defer rows.Close()
	for rows.Next() {
		var p policyPublication
		var selected string
		if err := rows.Scan(&d.Version, &selected, &p.ID, &p.Version, &p.Revision, &p.EventType, &p.Published, &p.Name, &p.Ready); err != nil {
			return d, target, classifyStoreError(err)
		}
		if p.ID == "" {
			continue
		}
		p.Ready = p.Ready && p.Published
		p.Status = "stopped"
		if p.Published {
			p.EffectiveRevision = p.Revision
			p.Status = "unavailable"
			if p.Ready {
				p.Status = "published"
				d.Available = append(d.Available, p)
			}
		}
		if selected == p.ID {
			d.Selected = &p
		}
		if p.ID == id {
			target = p
		}
	}
	if err := rows.Err(); err != nil {
		return d, target, classifyStoreError(err)
	}
	return d, target, nil
}

func lockPolicyTenant(ctx context.Context, tx *sql.Tx, tenant string) error {
	_, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,742190644))`, tenant)
	if err != nil {
		return classifyStoreError(err)
	}
	return nil
}

// Serialize changes per tenant, including the very first publication and a
// concurrent default selection. Failed changes roll back their idempotency key.
func (s *Store) changePolicy(ctx context.Context, tenant, key, digest string, change publicationChange, choice *defaultChange) (any, error) {
	if strings.HasPrefix(change.ID, rulePolicyPrefix) || (choice != nil && strings.HasPrefix(choice.ID, rulePolicyPrefix)) {
		return nil, coreFailure(409, "immutable_rule_policy")
	}
	db, err := s.database()
	if err != nil {
		return nil, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, classifyStoreError(err)
	}
	defer tx.Rollback()
	if err = lockPolicyTenant(ctx, tx, tenant); err != nil {
		return nil, err
	}
	op, id, next := "policy.publish", change.ID, change.Expected+1
	if choice != nil {
		op, id, next = "policy.default", tenant, choice.Expected+1
	}
	rec, replay, err := beginIdempotencyTx(ctx, tx, tenant, op, key, digest, "policy", id, next)
	if err != nil {
		return nil, err
	}
	if !replay {
		if choice != nil {
			d, p, err := readPolicies(ctx, tx, tenant, choice.ID, 0)
			if err != nil {
				return nil, err
			}
			if d.Version != choice.Expected {
				return nil, storeErr(StoreErrorVersionConflict)
			}
			if choice.ID != "" && (!p.Ready || p.EventType == "direct") {
				return nil, coreFailure(409, "default_policy_unavailable")
			}
			_, err = tx.ExecContext(ctx, `INSERT INTO notification_policy_defaults(tenant_id,version,group_id) VALUES($1,$2,NULLIF($3,''))`, tenant, next, choice.ID)
			if err != nil {
				return nil, classifyStoreError(err)
			}
		} else if err := s.publishPolicy(ctx, tx, tenant, change); err != nil {
			return nil, err
		}
	} else {
		next = rec.ResourceVersion
	}
	if choice != nil {
		id = ""
		next = 0
	}
	d, p, err := readPolicies(ctx, tx, tenant, id, next)
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, classifyStoreError(err)
	}
	if choice != nil {
		return d, nil
	}
	return p, nil
}

func (s *Store) publishPolicy(ctx context.Context, tx *sql.Tx, tenant string, change publicationChange) error {
	d, prev, err := readPolicies(ctx, tx, tenant, change.ID, 0)
	if err != nil {
		return err
	}
	if change.Expected != prev.Version {
		return storeErr(StoreErrorVersionConflict)
	}
	revision, purpose := prev.Revision, prev.EventType
	publish := change.Operation == "publish"
	if publish {
		var current int64
		if err := tx.QueryRowContext(ctx, `SELECT current_revision FROM notification_groups WHERE tenant_id=$1 AND id=$2 FOR UPDATE`, tenant, change.ID).Scan(&current); err != nil {
			return classifyStoreError(err)
		}
		if current != change.Revision {
			return storeErr(StoreErrorVersionConflict)
		}
		revision = current
		purpose, err = s.publicationPurpose(ctx, tx, tenant, change.ID, revision)
		if err != nil {
			return err
		}
		if d.Selected != nil && purpose == "direct" {
			return coreFailure(409, "event_type_mismatch")
		}
	} else if change.Operation != "unpublish" || !prev.Published {
		return coreFailure(409, "policy_not_published")
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO notification_policy_publications(tenant_id,group_id,version,group_revision,published,event_type) VALUES($1,$2,$3,$4,$5,$6)`, tenant, change.ID, prev.Version+1, revision, publish, purpose)
	if err != nil {
		return classifyStoreError(err)
	}
	return nil
}

// Resolve both choices as of the business event, never as of the retry. A
// stop is itself a record and must not be filtered out before taking LIMIT 1.
func (s *Store) PolicyAt(ctx context.Context, tenant, deployment, id string, at time.Time) (policyPublication, error) {
	if deployment == "" || deployment != s.managedSourceDeployment {
		return policyPublication{}, coreFailure(403, "source_scope_mismatch")
	}
	db, err := s.database()
	if err != nil {
		return policyPublication{}, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return policyPublication{}, classifyStoreError(err)
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock_shared(hashtextextended($1,742190644))`, tenant); err != nil {
		return policyPublication{}, classifyStoreError(err)
	}
	var p policyPublication
	err = tx.QueryRowContext(ctx, `
        WITH choice AS (
            SELECT COALESCE(NULLIF($2,''),(SELECT group_id FROM notification_policy_defaults
                WHERE tenant_id=$1 AND effective_at<=$3 ORDER BY version DESC LIMIT 1),'') AS id
        )
        SELECT c.id,COALESCE(p.group_revision,0),COALESCE(p.published,false),COALESCE(p.event_type,'')
        FROM choice c LEFT JOIN LATERAL (
            SELECT group_revision,published,event_type FROM notification_policy_publications
            WHERE tenant_id=$1 AND group_id=c.id AND effective_at<=$3 ORDER BY version DESC LIMIT 1
        ) p ON true`, tenant, id, at.UTC().Truncate(time.Microsecond)).Scan(&p.ID, &p.Revision, &p.Published, &p.EventType)
	if err != nil {
		return p, classifyStoreError(err)
	}
	return p, nil
}

func (s *Store) publicationPurpose(ctx context.Context, tx *sql.Tx, tenant, id string, revision int64) (string, error) {
	group, err := s.readGroupRevision(ctx, tx, tenant, id, revision)
	if err != nil {
		return "", err
	}
	var ready bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM notification_policy_ready_revisions WHERE tenant_id=$1 AND group_id=$2 AND group_revision=$3)`, tenant, id, revision).Scan(&ready); err != nil {
		return "", classifyStoreError(err)
	}
	if !group.Enabled || !ready {
		return "", coreFailure(409, "policy_unavailable")
	}
	return snapshotEventType(ctx, tenant, group.Bindings, func(ctx context.Context, tenant, id string) (TemplateVersion, error) {
		return scanTemplateVersion(tx.QueryRowContext(ctx, "SELECT "+versionColumns+" FROM notification_template_versions WHERE tenant_id=$1 AND id=$2", tenant, id))
	})
}

// A fixed group revision may mix unrestricted content with a single template
// purpose. Never infer the purpose from the editable template or its latest revision.
func snapshotEventType(ctx context.Context, tenant string, bindings []contract.GroupBinding, lookup func(context.Context, string, string) (TemplateVersion, error)) (string, error) {
	purpose := ""
	seen := make(map[string]bool)
	for _, b := range bindings {
		var content contentBinding
		if contract.DecodeStrictJSON(b.ContentBinding, &content) != nil {
			return "", coreFailure(400, "invalid_content_binding")
		}
		switch content.Kind {
		case "text", "template":
			if content.VersionID != "" {
				return "", coreFailure(400, "invalid_content_binding")
			}
			continue
		case "templateVersion":
			if content.VersionID == "" {
				return "", coreFailure(400, "invalid_content_binding")
			}
		default:
			return "", coreFailure(400, "invalid_content_binding")
		}
		if seen[content.VersionID] {
			continue
		}
		version, err := lookup(ctx, tenant, content.VersionID)
		if err != nil {
			return "", err
		}
		if version.TemplateVersionID != content.VersionID || (version.EventType != "alarm" && version.EventType != "direct") || (purpose != "" && purpose != version.EventType) {
			return "", coreFailure(409, "event_type_mismatch")
		}
		purpose = version.EventType
		seen[content.VersionID] = true
	}
	return purpose, nil
}
