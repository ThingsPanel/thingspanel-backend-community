package notification

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"

	"encore.app/l3-core/notification/contract"
)

const uninstallPath = "/api/v2/notification-plugin-installations/uninstall"

func (h *ManagementHTTPHandler) uninstallNotificationPlugin(w http.ResponseWriter, r *http.Request, principal UserPrincipal) {
	var selection installSelection
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1024))
	key := r.Header.Get("Idempotency-Key")
	hash := sha256.Sum256(raw)
	digest := hex.EncodeToString(hash[:])
	if err != nil || contract.DecodeStrictJSON(raw, &selection) != nil || !validRemoval(selection) || !validManagementRequest(key, digest) {
		writeManagementError(w, r, 400, ErrManagementInvalid)
		return
	}
	store, ok := h.service.platformPlugins.(*Store)
	if !ok || h.service.privacy == nil || h.service.privacy.Check() != nil {
		writeManagementError(w, r, 503, ErrManagementUnavailable)
		return
	}
	releaseMu.Lock()
	defer releaseMu.Unlock()
	reason, err := store.removeRelease(r.Context(), selection, platformActorScope(principal), key, digest)
	if err != nil {
		writeManagementError(w, r, 503, ErrManagementUnavailable)
		return
	}
	if reason != "" {
		w.WriteHeader(409)
		_ = json.NewEncoder(w).Encode(contract.DomainError{Code: 409, Message: "plugin has dependencies", Details: contract.ErrorDetail{Reason: reason}, RequestID: newStableID()})
		return
	}
	writeManagementSuccess(w, r, 200, map[string]string{"pluginId": selection.ID, "pluginVersion": selection.Version, "status": "uninstalled"})
}

// Retire disabled resources without deleting immutable configuration and delivery history.
// A failed socket call rolls back the archive. Retrying the installer stop is safe.
func (s *Store) removeRelease(ctx context.Context, selection installSelection, actor, key, digest string) (string, error) {
	db, err := s.database()
	if err != nil {
		return "", err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	_, replay, err := beginIdempotencyTx(ctx, tx, actor, "plugin.uninstall", key, digest, "release", selection.ID, 1)
	if err != nil || replay {
		return "", err
	}
	var id, origin string
	var enabled bool
	err = tx.QueryRowContext(ctx, `SELECT id,origin,enabled FROM notification_plugin_registrations WHERE plugin_id=$1 AND plugin_version=$2 AND archived_at IS NULL FOR UPDATE`, selection.ID, selection.Version).Scan(&id, &origin, &enabled)
	if err != nil && err != sql.ErrNoRows {
		return "", err
	}
	if err == nil {
		if !validInstalledOrigin(selection, origin) {
			return "plugin_in_use", nil
		}
		if enabled {
			return "plugin_enabled", nil
		}
		// Lock the current accounts before reading their enabled state and live references.
		if _, err = tx.ExecContext(ctx, `SELECT i.id FROM notification_instances i JOIN notification_instance_configs c ON c.tenant_id=i.tenant_id AND c.instance_id=i.id AND c.config_version=i.current_config_version WHERE c.plugin_registration_id=$1 FOR UPDATE OF i`, id); err != nil {
			return "", err
		}
		var reason string
		err = tx.QueryRowContext(ctx, `WITH accounts AS (
 SELECT i.tenant_id,i.id,i.enabled FROM notification_instances i JOIN notification_instance_configs c
 ON c.tenant_id=i.tenant_id AND c.instance_id=i.id AND c.config_version=i.current_config_version WHERE c.plugin_registration_id=$1)
 SELECT CASE
 WHEN EXISTS(SELECT 1 FROM accounts WHERE enabled) THEN 'plugin_active_instances'
 WHEN EXISTS(SELECT 1 FROM notification_plugin_grants WHERE registration_id=$1 AND enabled) THEN 'plugin_active_grants'
 WHEN EXISTS(SELECT 1 FROM accounts a JOIN notification_group_bindings b ON b.tenant_id=a.tenant_id AND b.instance_id=a.id
 JOIN notification_groups g ON g.tenant_id=b.tenant_id AND g.id=b.group_id AND g.current_revision=b.group_revision
 JOIN notification_group_revisions r ON r.tenant_id=g.tenant_id AND r.group_id=g.id AND r.revision=g.current_revision WHERE r.enabled)
 OR EXISTS(SELECT 1 FROM notification_deliveries d JOIN notification_instance_configs c ON c.tenant_id=d.tenant_id AND c.instance_id=d.instance_id AND c.config_version=d.config_version
 WHERE c.plugin_registration_id=$1 AND (d.dispatch_status='sending' OR (d.dispatch_status='accepted' AND d.delivery_status='pending') OR (d.dispatch_status='queued' AND d.expires_at>NOW())))
 THEN 'plugin_in_use' ELSE '' END`, id).Scan(&reason)
		if err != nil || reason != "" {
			return reason, err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE notification_instances i SET archived_at=NOW() FROM notification_instance_configs c WHERE c.tenant_id=i.tenant_id AND c.instance_id=i.id AND c.config_version=i.current_config_version AND c.plugin_registration_id=$1`, id); err != nil {
			return "", err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE notification_plugin_registrations SET archived_at=NOW(),auth_ciphertext=''::bytea WHERE id=$1`, id); err != nil {
			return "", err
		}
	}
	if _, err = callInstaller(ctx, selection, "/uninstall"); err != nil {
		return "", err
	}
	return "", tx.Commit()
}

const genericPluginOrigin = "https://notification-gateway:5443"

func validInstalledOrigin(selection installSelection, origin string) bool {
	if validGenericOrigin(origin) {
		return validManifestToken(selection.ID) && validManifestToken(selection.Version)
	}
	if !validRemoval(selection) {
		return false
	}
	if selection.ID == "thingspanel.wecom" {
		return origin == "https://notification-wecom:5443" || (os.Getenv("TP_INSTALL_TEST_LOOPBACK") == "1" && origin == "http://127.0.0.1:45911")
	}
	if selection.ID == "thingspanel.aliyunvoice" {
		return origin == "https://notification-aliyunvoice:5443" || (os.Getenv("TP_INSTALL_TEST_LOOPBACK") == "1" && origin == "http://127.0.0.1:45900")
	}
	if selection.ID == "thingspanel.aliyunsms" {
		return origin == "https://notification-aliyunsms:5443"
	}
	return origin == "https://notification-dingtalk:5443" || origin == "http://127.0.0.1:45878"
}

func validGenericOrigin(origin string) bool {
	return origin == genericPluginOrigin || (os.Getenv("TP_INSTALL_TEST_LOOPBACK") == "1" && origin == "http://127.0.0.1:45930")
}
