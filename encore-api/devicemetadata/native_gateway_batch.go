package devicemetadata

import (
	"context"
	"encoding/json"
	"encore.app/pkg/dbx"
	"net/http"
)

type gatewayAttachment struct {
	id, etag   string
	membership nativeSetGatewayMembershipInput
}

func applyGatewayBatchTx(ctx context.Context, tx dbx.Tx, identity nativeDeviceWriteIdentity, command metadataWriteCommand, gateway string, items []gatewayAttachment) (metadataWriteResponse, metadataWriteAudit, error) {
	requestID := command.RequestID
	var operations []NativeOperation
	var ids []string
	for _, item := range items {
		response, _, err := applyGatewayMembership(ctx, tx, identity, command, item.id, item.etag, item.membership, true)
		if err != nil {
			return metadataWriteResponse{}, metadataWriteAudit{}, err
		}
		var accepted NativeOperationResponse
		if err := json.Unmarshal(response.Body, &accepted); err != nil {
			return metadataWriteResponse{}, metadataWriteAudit{}, err
		}
		operations = append(operations, accepted.Data)
		ids = append(ids, item.id)
	}
	// Only changed members have outbox rows. Keep the complete set on each
	// row so a dispatcher page boundary cannot split the runtime transaction.
	ops := make([]string, 0, len(operations))
	for _, op := range operations {
		ops = append(ops, op.ID)
	}
	raw, err := json.Marshal(ops)
	if err != nil {
		return metadataWriteResponse{}, metadataWriteAudit{}, err
	}
	if _, err = tx.Exec(ctx, `WITH batch AS (
            SELECT operation_id FROM device_runtime_outbox WHERE tenant_id=$1 AND kind='gateway_binding'
            AND operation_id IN (SELECT value::uuid FROM jsonb_array_elements_text($2::jsonb)))
            UPDATE device_runtime_outbox SET desired=desired || jsonb_build_object('batchOperations',
            (SELECT jsonb_agg(operation_id ORDER BY operation_id) FROM batch))
            WHERE tenant_id=$1 AND operation_id IN (SELECT operation_id FROM batch)`, identity.tenantID, raw); err != nil {
		return metadataWriteResponse{}, metadataWriteAudit{}, err
	}
	changes, _ := json.Marshal(map[string]any{"childIds": ids})
	data, err := json.Marshal(map[string]any{"data": operations, "meta": RequestMeta{RequestID: requestID}})
	return metadataWriteResponse{Status: http.StatusAccepted, Body: data}, metadataWriteAudit{ResourceKind: "device", ResourceID: gateway, RedactedChanges: changes}, err
}
