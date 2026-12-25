package devicemetadata

import (
	"context"
	"encoding/json"
	"os"

	"encore.app/internal/runtimeowner"
	"encore.app/pkg/dbx"
)

func managedProtocolTx(ctx context.Context, tx dbx.Tx, tenant, id string) (string, error) {
	var protocol string
	err := tx.QueryRow(ctx, `SELECT COALESCE((SELECT t.configuration->'access'->>'protocol' FROM device_access_bindings b
 JOIN device_access_templates t ON t.id=b.template_id AND t.tenant_id=b.tenant_id
 WHERE b.tenant_id=$1 AND b.device_id=$2 AND t.configuration->'access'->>'mode'='protocol_connector'),'')`, tenant, id).Scan(&protocol)
	switch protocol {
	case "MODBUS_TCP", "MODBUS_RTU", "HTTP":
		return protocol, err
	}
	return "", err
}

// A management change does not grant permission to acquire data. Invalidate
// the old generation even if activation was still pending. Children must
// explicitly reapply after their transport was disabled.
func fencePluginTx(ctx context.Context, tx dbx.Tx, tenant, id, actor, protocol string) error {
	raw := pluginTenant(protocol, tenant)
	if raw == "" || pluginProvider() == "" {
		return pluginDenied()
	}
	rows, e := tx.Query(ctx, `SELECT d.id::text FROM devices d JOIN device_access_bindings b ON b.tenant_id=d.tenant_id AND b.device_id=d.id
 WHERE d.tenant_id=$1 AND (d.id=$2 OR (d.id IN (SELECT child_device_id FROM gateway_memberships WHERE tenant_id=$1 AND gateway_device_id=$2)
 AND EXISTS(SELECT 1 FROM device_runtime_outbox o WHERE o.tenant_id=d.tenant_id AND o.device_id=d.id AND o.kind='device_activation')))
 AND d.deleted_at IS NULL ORDER BY d.id FOR UPDATE OF d,b`, tenant, id)
	if e != nil {
		return e
	}
	var ids []string
	for rows.Next() {
		var key string
		if e = rows.Scan(&key); e != nil {
			rows.Close()
			return e
		}
		ids = append(ids, key)
	}
	rows.Close()
	if e = rows.Err(); e != nil {
		return e
	}
	for _, key := range ids {
		if e = cancelPluginActivation(ctx, tx, tenant, key); e != nil {
			return e
		}
		if _, e = tx.Exec(ctx, `UPDATE device_access_bindings SET configuration_generation=configuration_generation+1,
        updated_by=$3,updated_at=NOW() WHERE tenant_id=$1 AND device_id=$2`, tenant, key, actor); e != nil {
			return e
		}
		if _, e = tx.Exec(ctx, `UPDATE devices SET activation_state='inactive',activated_at=NULL,activation_time_source='not_activated',
        resource_version=resource_version+1,updated_by=$3,updated_at=NOW() WHERE tenant_id=$1 AND id=$2`, tenant, key, actor); e != nil {
			return e
		}
	}
	store, e := pluginStore()
	if e != nil {
		return e
	}
	return runtimeowner.DisablePluginTarget(ctx, store, raw, os.Getenv("TP_SOURCE_DEPLOYMENT_ID"), id)
}

func setPluginStateTx(ctx context.Context, tx dbx.Tx, cmd metadataWriteCommand, d *NativeDevice, state, protocol, digest string) (metadataWriteResponse, metadataWriteAudit, error) {
	var r metadataWriteResponse
	var a metadataWriteAudit
	before, after := d.ResourceVersion, d.ResourceVersion
	if state != d.AdministrativeState {
		if err := fencePluginTx(ctx, tx, cmd.TenantID, d.ID, cmd.SubjectID, protocol); err != nil {
			return r, a, err
		}
		if _, err := tx.Exec(ctx, `UPDATE devices SET administrative_state=$3 WHERE tenant_id=$1 AND id=$2`, cmd.TenantID, d.ID, state); err != nil {
			return r, a, err
		}
		after++
	}
	opID, e := createCompletedDeviceOperationTx(ctx, tx, cmd.TenantID, cmd.SubjectID, operationKindAdministrativeState, d.ID, cmd.Operation, cmd.RequestID, digest)
	if e != nil {
		return r, a, e
	}
	op, e := loadNativeOperationEncoreTx(ctx, tx, cmd.TenantID, opID)
	if e != nil {
		return r, a, e
	}
	etag, e := nativeAdministrativeStateETag(NativeAdministrativeState{State: state, ResourceVersion: after})
	if e != nil {
		return r, a, e
	}
	r, e = operationAcceptedResponse(op, opID, cmd.RequestID, etag)
	changes, _ := json.Marshal(map[string]any{"administrativeState": state, "changed": before != after})
	return r, metadataWriteAudit{ResourceKind: "device", ResourceID: d.ID, BeforeVersion: &before, AfterVersion: &after, RedactedChanges: changes}, e
}
