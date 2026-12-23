package notification

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"

	"encore.app/l3-core/notification/contract"
	"github.com/google/uuid"
)

func (s *Store) CreateGroup(ctx context.Context, tenantID, idempotencyKey, requestDigest string, request contract.GroupCreate) (contract.GroupView, error) {
	return s.createGroup(ctx, tenantID, idempotencyKey, requestDigest, request, "", false)
}

// Immutable snapshots can be shared by identical rule definitions. Editing a rule
// replaces its reference and never mutates the version used by an in-flight event.
const rulePolicyPrefix = "rule-"

func (s *Store) createGroup(ctx context.Context, tenantID, idempotencyKey, requestDigest string, request contract.GroupCreate, purpose string, private bool) (contract.GroupView, error) {
	op := "group.create"
	if purpose != "" {
		op = "group.activate"
	}
	if !validIdempotencyInput(tenantID, op, idempotencyKey, requestDigest) || request.Name == "" {
		return contract.GroupView{}, storeErr(StoreErrorInvalid)
	}
	db, err := s.database()
	if err != nil {
		return contract.GroupView{}, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return contract.GroupView{}, classifyStoreError(err)
	}
	defer tx.Rollback()
	// Use the same lock order as activation and default selection, before locking the group.
	if request.ExpectedRouteVersion != nil {
		if err := lockPolicyTenant(ctx, tx, tenantID); err != nil {
			return contract.GroupView{}, err
		}
	}
	groupID := uuid.NewString()
	reused := false
	if private {
		groupID = rulePolicyPrefix + groupID
		// The configuration key deduplicates unchanged snapshots across edit sessions.
		existing, found, e := beginIdempotencyTx(ctx, tx, tenantID, "rule.snapshot", requestDigest, requestDigest, "group", groupID, 1)
		if e != nil {
			return contract.GroupView{}, e
		}
		if found {
			groupID = existing.ResourceID
			reused = true
		}
	}
	// The caller key still guards retries with a different payload.
	rec, replay, err := beginIdempotencyTx(ctx, tx, tenantID, op, idempotencyKey, requestDigest, "group", groupID, 1)
	if err != nil {
		return contract.GroupView{}, err
	}
	if replay || reused {
		replayID := groupID
		if replay {
			replayID = rec.ResourceID
		}
		if err := tx.Commit(); err != nil {
			return contract.GroupView{}, classifyStoreError(err)
		}
		return s.getGroupVersion(ctx, tenantID, replayID, 1)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO notification_groups(tenant_id,id,current_version,current_revision) VALUES($1,$2,1,1)`, tenantID, groupID); err != nil {
		return contract.GroupView{}, classifyStoreError(err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO notification_group_revisions(tenant_id,group_id,revision,version,name,enabled) VALUES($1,$2,1,1,$3,$4)`, tenantID, groupID, request.Name, request.Enabled); err != nil {
		return contract.GroupView{}, classifyStoreError(err)
	}
	if err := s.insertGroupBindings(ctx, tx, tenantID, groupID, 1, request.Enabled, request.Bindings); err != nil {
		return contract.GroupView{}, err
	}
	if request.ExpectedRouteVersion != nil {
		if err := s.applyGroupState(ctx, tx, tenantID, groupID, 1, request); err != nil {
			return contract.GroupView{}, err
		}
	} else if purpose != "" {
		actual, e := s.publicationPurpose(ctx, tx, tenantID, groupID, 1)
		if e != nil {
			return contract.GroupView{}, e
		}
		if actual != "" && actual != purpose {
			return contract.GroupView{}, coreFailure(409, "event_type_mismatch")
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO notification_policy_publications(tenant_id,group_id,version,group_revision,published,event_type) VALUES($1,$2,1,1,true,$3)`, tenantID, groupID, purpose); err != nil {
			return contract.GroupView{}, classifyStoreError(err)
		}
	}
	if err := tx.Commit(); err != nil {
		return contract.GroupView{}, classifyStoreError(err)
	}
	return s.getGroupVersion(ctx, tenantID, groupID, 1)
}

func (s *Store) UpdateGroup(ctx context.Context, tenantID, groupID, idempotencyKey, requestDigest string, request contract.GroupUpdate) (contract.GroupView, error) {
	if strings.HasPrefix(groupID, rulePolicyPrefix) {
		return contract.GroupView{}, coreFailure(409, "immutable_rule_policy")
	}
	if !validIdempotencyInput(tenantID, "group.update:"+groupID, idempotencyKey, requestDigest) || groupID == "" || request.ExpectedVersion < 1 || request.Name == "" {
		return contract.GroupView{}, storeErr(StoreErrorInvalid)
	}
	db, err := s.database()
	if err != nil {
		return contract.GroupView{}, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return contract.GroupView{}, classifyStoreError(err)
	}
	defer tx.Rollback()
	// Use the same lock order as activation and default selection, before locking the group.
	if request.ExpectedRouteVersion != nil {
		if err := lockPolicyTenant(ctx, tx, tenantID); err != nil {
			return contract.GroupView{}, err
		}
	}
	if record, err := findIdempotencyTx(ctx, tx, tenantID, "group.update:"+groupID, idempotencyKey); err != nil {
		return contract.GroupView{}, err
	} else if record != nil {
		if record.Digest != requestDigest {
			return contract.GroupView{}, storeErr(StoreErrorConflict)
		}
		if err := tx.Commit(); err != nil {
			return contract.GroupView{}, classifyStoreError(err)
		}
		return s.getGroupVersion(ctx, tenantID, record.ResourceID, record.ResourceVersion)
	}
	var current int64
	if err := tx.QueryRowContext(ctx, `SELECT current_version FROM notification_groups WHERE tenant_id=$1 AND id=$2 FOR UPDATE`, tenantID, groupID).Scan(&current); err != nil {
		return contract.GroupView{}, classifyStoreError(err)
	}
	if record, err := findIdempotencyTx(ctx, tx, tenantID, "group.update:"+groupID, idempotencyKey); err != nil {
		return contract.GroupView{}, err
	} else if record != nil {
		if record.Digest != requestDigest {
			return contract.GroupView{}, storeErr(StoreErrorConflict)
		}
		if err := tx.Commit(); err != nil {
			return contract.GroupView{}, classifyStoreError(err)
		}
		return s.getGroupVersion(ctx, tenantID, record.ResourceID, record.ResourceVersion)
	}
	if capable, httpRequest := ctx.Value(bindingCapability{}).(bool); httpRequest {
		old, e := s.readGroupRevision(ctx, tx, tenantID, groupID, 0)
		if e != nil {
			return contract.GroupView{}, e
		}
		if !supportsBindings(old.Bindings, capable) || !supportsBindings(request.Bindings, capable) {
			return contract.GroupView{}, coreFailure(409, "binding_upgrade_required")
		}
	}
	if current != request.ExpectedVersion {
		return contract.GroupView{}, storeErr(StoreErrorVersionConflict)
	}
	next := current + 1
	if _, _, err := beginIdempotencyTx(ctx, tx, tenantID, "group.update:"+groupID, idempotencyKey, requestDigest, "group", groupID, next); err != nil {
		return contract.GroupView{}, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO notification_group_revisions(tenant_id,group_id,revision,version,name,enabled) VALUES($1,$2,$3,$3,$4,$5)`, tenantID, groupID, next, request.Name, request.Enabled); err != nil {
		return contract.GroupView{}, classifyStoreError(err)
	}
	if err := s.insertGroupBindings(ctx, tx, tenantID, groupID, next, request.Enabled, request.Bindings); err != nil {
		return contract.GroupView{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE notification_groups SET current_version=$3,current_revision=$3,updated_at=NOW() WHERE tenant_id=$1 AND id=$2`, tenantID, groupID, next); err != nil {
		return contract.GroupView{}, classifyStoreError(err)
	}
	if request.ExpectedRouteVersion != nil {
		if err := s.applyGroupState(ctx, tx, tenantID, groupID, next, request.GroupCreate); err != nil {
			return contract.GroupView{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return contract.GroupView{}, classifyStoreError(err)
	}
	return s.getGroupVersion(ctx, tenantID, groupID, next)
}

// An inactive edit must never stop an active policy. Stopping is an explicit list action.
func (s *Store) applyGroupState(ctx context.Context, tx *sql.Tx, tenant, id string, revision int64, request contract.GroupCreate) error {
	expected := *request.ExpectedRouteVersion
	if request.Enabled {
		return s.publishPolicy(ctx, tx, tenant, publicationChange{ID: id, Expected: expected, Revision: revision, Operation: "publish"})
	}
	_, current, err := readPolicies(ctx, tx, tenant, id, 0)
	if err != nil {
		return err
	}
	if current.Published || current.Version != expected {
		return storeErr(StoreErrorVersionConflict)
	}
	return nil
}

func (s *Store) GetGroup(ctx context.Context, tenantID, groupID string) (contract.GroupView, error) {
	return s.getGroupVersion(ctx, tenantID, groupID, 0)
}

func (s *Store) ResolvePublished(ctx context.Context, tenantID, groupID string, revision int64) (contract.GroupView, error) {
	view, err := s.getGroupVersion(ctx, tenantID, groupID, revision)
	if err != nil {
		return contract.GroupView{}, err
	}
	if !view.Enabled {
		return contract.GroupView{}, storeErr(StoreErrorNotFound)
	}
	return view, nil
}

func (s *Store) ListGroups(ctx context.Context, tenantID string) ([]contract.GroupView, error) {
	db, err := s.database()
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT id,current_revision FROM notification_groups WHERE tenant_id=$1 AND id NOT LIKE $2 ORDER BY updated_at DESC,id`, tenantID, rulePolicyPrefix+"%")
	if err != nil {
		return nil, classifyStoreError(err)
	}
	defer rows.Close()
	type key struct {
		id  string
		rev int64
	}
	var keys []key
	for rows.Next() {
		var k key
		if err := rows.Scan(&k.id, &k.rev); err != nil {
			return nil, classifyStoreError(err)
		}
		keys = append(keys, k)
	}
	if err := rows.Err(); err != nil {
		return nil, classifyStoreError(err)
	}
	views := make([]contract.GroupView, 0, len(keys))
	for _, k := range keys {
		v, err := s.getGroupVersion(ctx, tenantID, k.id, k.rev)
		if err != nil {
			return nil, err
		}
		views = append(views, v)
	}
	return views, nil
}

func (s *Store) getGroupVersion(ctx context.Context, tenantID, groupID string, revision int64) (contract.GroupView, error) {
	db, err := s.database()
	if err != nil {
		return contract.GroupView{}, err
	}
	return s.readGroupRevision(ctx, db, tenantID, groupID, revision)
}

type groupRevisionReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func (s *Store) readGroupRevision(ctx context.Context, db groupRevisionReader, tenantID, groupID string, revision int64) (contract.GroupView, error) {
	var view contract.GroupView
	err := db.QueryRowContext(ctx, `SELECT group_id,name,enabled,revision,version FROM notification_group_revisions WHERE tenant_id=$1 AND group_id=$2 AND revision=COALESCE(NULLIF($3,0),(SELECT current_revision FROM notification_groups WHERE tenant_id=$1 AND id=$2))`, tenantID, groupID, revision).Scan(&view.ID, &view.Name, &view.Enabled, &view.Revision, &view.Version)
	if err != nil {
		return contract.GroupView{}, classifyStoreError(err)
	}
	rows, err := db.QueryContext(ctx, `SELECT binding_id,instance_id,recipient_source_key_ref,recipient_source_ciphertext,recipient_source_aad_version,content_binding_key_ref,content_binding_ciphertext,content_binding_aad_version FROM notification_group_bindings WHERE tenant_id=$1 AND group_id=$2 AND group_revision=$3 ORDER BY binding_id`, tenantID, groupID, view.Revision)
	if err != nil {
		return contract.GroupView{}, classifyStoreError(err)
	}
	defer rows.Close()
	for rows.Next() {
		var b contract.GroupBinding
		var rkey, ckey string
		var rc, cc []byte
		var rav, cav int
		if err := rows.Scan(&b.BindingID, &b.InstanceID, &rkey, &rc, &rav, &ckey, &cc, &cav); err != nil {
			return contract.GroupView{}, classifyStoreError(err)
		}
		raw, err := s.open(ctx, SnapshotAAD{ScopeKind: "tenant", TenantID: tenantID, ResourceID: groupID, Version: view.Revision, Purpose: "group-binding-recipient", Slot: b.BindingID}, ProtectedSnapshot{KeyRef: rkey, Ciphertext: rc, AADVersion: rav})
		if err != nil {
			return contract.GroupView{}, storeErr(StoreErrorUnavailable)
		}
		b.RecipientSource = raw
		raw, err = s.open(ctx, SnapshotAAD{ScopeKind: "tenant", TenantID: tenantID, ResourceID: groupID, Version: view.Revision, Purpose: "group-binding-content", Slot: b.BindingID}, ProtectedSnapshot{KeyRef: ckey, Ciphertext: cc, AADVersion: cav})
		if err != nil {
			return contract.GroupView{}, storeErr(StoreErrorUnavailable)
		}
		b.ContentBinding = raw
		view.Bindings = append(view.Bindings, b)
	}
	if err := rows.Err(); err != nil {
		return contract.GroupView{}, classifyStoreError(err)
	}
	if view.Bindings == nil {
		view.Bindings = []contract.GroupBinding{}
	}
	view.MigrationState = "native"
	return view, nil
}

func (s *Store) insertGroupBindings(ctx context.Context, tx *sql.Tx, tenantID, groupID string, revision int64, enabled bool, bindings []contract.GroupBinding) error {
	seen := map[string]bool{}
	for _, b := range bindings {
		if b.BindingID == "" || b.InstanceID == "" || seen[b.BindingID] || !json.Valid(b.RecipientSource) || !json.Valid(b.ContentBinding) {
			return storeErr(StoreErrorInvalid)
		}
		seen[b.BindingID] = true
		var exists bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM notification_instances WHERE tenant_id=$1 AND id=$2 AND archived_at IS NULL AND (NOT $3 OR enabled=TRUE) FOR SHARE)`, tenantID, b.InstanceID, enabled).Scan(&exists); err != nil {
			return classifyStoreError(err)
		}
		if !exists {
			return storeErr(StoreErrorNotFound)
		}
		if err := s.checkGroupReferences(ctx, tx, tenantID, groupID, revision, b); err != nil {
			return err
		}
		r, err := s.seal(ctx, SnapshotAAD{ScopeKind: "tenant", TenantID: tenantID, ResourceID: groupID, Version: revision, Purpose: "group-binding-recipient", Slot: b.BindingID}, b.RecipientSource)
		if err != nil {
			return err
		}
		c, err := s.seal(ctx, SnapshotAAD{ScopeKind: "tenant", TenantID: tenantID, ResourceID: groupID, Version: revision, Purpose: "group-binding-content", Slot: b.BindingID}, b.ContentBinding)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO notification_group_bindings(tenant_id,group_id,group_revision,binding_id,instance_id,recipient_source_key_ref,recipient_source_ciphertext,recipient_source_aad_version,content_binding_key_ref,content_binding_ciphertext,content_binding_aad_version) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`, tenantID, groupID, revision, b.BindingID, b.InstanceID, r.KeyRef, r.Ciphertext, r.AADVersion, c.KeyRef, c.Ciphertext, c.AADVersion); err != nil {
			return classifyStoreError(err)
		}
	}
	return nil
}

func (s *Store) checkGroupReferences(ctx context.Context, tx *sql.Tx, tenant, id string, rev int64, b contract.GroupBinding) error {
	var a recipientBinding
	var c contentBinding
	if json.Unmarshal(b.RecipientSource, &a) != nil || json.Unmarshal(b.ContentBinding, &c) != nil {
		return storeErr(StoreErrorInvalid)
	}
	if a.Kind != "recipientGroup" && c.Kind != "templateVersion" {
		return nil
	}
	if !supportsBindings([]contract.GroupBinding{b}, true) {
		return storeErr(StoreErrorInvalid)
	}
	if a.GroupID != "" {
		var version int64
		if err := tx.QueryRowContext(ctx, "SELECT version FROM notification_recipient_groups WHERE tenant_id=$1 AND id=$2 FOR SHARE", tenant, a.GroupID).Scan(&version); err != nil {
			return classifyStoreError(err)
		}
	}
	if c.VersionID == "" {
		return nil
	}
	var state, channel, instanceChannel string
	err := tx.QueryRowContext(ctx, `SELECT t.state,v.channel,ic.channel FROM notification_template_versions v
 JOIN notification_templates t ON t.tenant_id=v.tenant_id AND t.id=v.template_id
 JOIN notification_instances i ON i.tenant_id=v.tenant_id AND i.id=$3
 JOIN notification_instance_configs ic ON ic.tenant_id=i.tenant_id AND ic.instance_id=i.id AND ic.config_version=i.current_config_version
 WHERE v.tenant_id=$1 AND v.id=$2 FOR SHARE OF t,i`, tenant, c.VersionID, b.InstanceID).Scan(&state, &channel, &instanceChannel)
	if err != nil {
		return classifyStoreError(err)
	}
	if channel != instanceChannel {
		return coreFailure(422, "channel_mismatch")
	}
	if state != "archived" {
		return nil
	}
	if rev > 1 {
		old, e := s.readGroupRevision(ctx, tx, tenant, id, rev-1)
		if e != nil {
			return e
		}
		for _, prior := range old.Bindings {
			var prev contentBinding
			if prior.BindingID == b.BindingID && prior.InstanceID == b.InstanceID && json.Unmarshal(prior.ContentBinding, &prev) == nil && prev.VersionID == c.VersionID {
				return nil
			}
		}
	}
	return coreFailure(422, "template_archived")
}
