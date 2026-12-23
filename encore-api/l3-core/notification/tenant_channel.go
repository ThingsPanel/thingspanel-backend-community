package notification

import (
	"context"
	"database/sql"
	"net/http"
	"strconv"
)

func (h *ManagementHTTPHandler) archiveChannel(w http.ResponseWriter, r *http.Request, p UserPrincipal, id string) {
	if !canManageTenantAccounts(p) {
		writeManagementError(w, r, 403, ErrIdentityForbidden)
		return
	}
	v, err := strconv.ParseInt(r.URL.Query().Get("expectedVersion"), 10, 64)
	if err != nil || v < 1 {
		writeManagementError(w, r, 400, ErrManagementInvalid)
		return
	}
	repo, ok := h.service.instances.(interface {
		archiveChannel(context.Context, string, string, int64) error
	})
	if !ok {
		writeManagementError(w, r, 503, ErrManagementUnavailable)
		return
	}
	if err := repo.archiveChannel(r.Context(), p.TenantID, id, v); err != nil {
		err = mapManagementError(err)
		writeManagementError(w, r, managementStatus(err), err)
		return
	}
	writeManagementSuccess(w, r, 200, map[string]bool{"archived": true})
}

// Keep immutable configs and delivery history. An active channel, a draft or
// published policy reference, and any pending delivery block removal.
func (s *Store) archiveChannel(ctx context.Context, tenant, id string, version int64) error {
	db, err := s.database()
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return classifyStoreError(err)
	}
	defer tx.Rollback()
	var current int64
	if err = tx.QueryRowContext(ctx, "SELECT version FROM notification_instances WHERE tenant_id=$1 AND id=$2 AND archived_at IS NULL AND NOT enabled FOR UPDATE", tenant, id).Scan(&current); err != nil {
		if err == sql.ErrNoRows {
			return storeErr(StoreErrorConflict)
		}
		return classifyStoreError(err)
	}
	if current != version {
		return storeErr(StoreErrorVersionConflict)
	}
	res, err := tx.ExecContext(ctx, `UPDATE notification_instances i SET archived_at=NOW(),updated_at=NOW()
 WHERE tenant_id=$1 AND id=$2 AND version=$3 AND NOT enabled AND archived_at IS NULL
 AND NOT EXISTS(SELECT 1 FROM notification_group_bindings b
 JOIN notification_groups g ON g.id=b.group_id AND g.tenant_id=b.tenant_id
 WHERE b.tenant_id=$1 AND b.instance_id=$2 AND (b.group_revision=g.current_revision OR b.group_revision=(
 SELECT CASE WHEN published THEN group_revision END FROM notification_policy_publications
 WHERE tenant_id=b.tenant_id AND group_id=b.group_id ORDER BY version DESC LIMIT 1)))
 AND NOT EXISTS(SELECT 1 FROM notification_deliveries WHERE tenant_id=$1 AND instance_id=$2 AND
 (dispatch_status='sending' OR (dispatch_status='accepted' AND delivery_status='pending') OR (dispatch_status='queued' AND expires_at>NOW())))`, tenant, id, version)
	if err != nil {
		return classifyStoreError(err)
	}
	count, err := res.RowsAffected()
	if err != nil {
		return classifyStoreError(err)
	}
	if count == 0 {
		return storeErr(StoreErrorConflict)
	}
	if err := tx.Commit(); err != nil {
		return classifyStoreError(err)
	}
	return nil
}
