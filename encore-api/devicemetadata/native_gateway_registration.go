package devicemetadata

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"unicode/utf8"

	"encore.app/pkg/dbx"
	"encore.dev/beta/errs"
	"github.com/google/uuid"
)

type newGatewayChild struct {
	input      NativeCreateDeviceInput
	membership nativeSetGatewayMembershipInput
}

func decodeNewGatewayChildren(body []byte) ([]newGatewayChild, error) {
	fields, err := strictJSONObject(body)
	if err != nil {
		return nil, err
	}
	if err = rejectUnknown(fields, setOf("gatewayId", "children")); err != nil {
		return nil, err
	}
	var children []json.RawMessage
	if json.Unmarshal(fields["children"], &children) != nil || len(children) == 0 || len(children) > 100 {
		return nil, invalid("children", "expected 1 to 100 children")
	}
	addresses, numbers := map[string]bool{}, map[string]bool{}
	var result []newGatewayChild
	for _, raw := range children {
		child, err := strictJSONObject(raw)
		if err != nil {
			return nil, err
		}
		if err = rejectUnknown(child, setOf("deviceNumber", "name", "subdeviceAddress")); err != nil {
			return nil, err
		}
		payload, _ := json.Marshal(map[string]json.RawMessage{"gatewayId": fields["gatewayId"], "subdeviceAddress": child["subdeviceAddress"]})
		m, err := decodeNativeSetGatewayMembership(payload)
		if err != nil {
			return nil, err
		}
		if m.GatewayID == nil || m.SubdeviceAddress == nil || utf8.RuneCountInString(*m.SubdeviceAddress) > 36 || addresses[*m.SubdeviceAddress] {
			return nil, invalid("subdeviceAddress", "expected unique gateway address of up to 36 characters")
		}
		addresses[*m.SubdeviceAddress] = true
		delete(child, "subdeviceAddress")
		child["deviceKind"] = json.RawMessage(`"subdevice"`)
		child["initialGroupIds"] = json.RawMessage(`[]`)
		payload, _ = json.Marshal(child)
		input, err := DecodeNativeCreateDevice(payload)
		if err != nil {
			return nil, err
		}
		if !validAccessTemplateText(input.Name, 1, 128, true) || !input.DeviceNumberPresent || numbers[input.DeviceNumber] || utf8.RuneCountInString(input.DeviceNumber) > 36 {
			return nil, invalid("children", "expected a name and unique runtime device number of up to 36 characters")
		}
		numbers[input.DeviceNumber] = true
		result = append(result, newGatewayChild{input, m})
	}
	return result, nil
}

//encore:api auth raw method=POST path=/api/v2/gateway-child-registrations
func (s *Service) RegisterGatewayChildren(w http.ResponseWriter, r *http.Request) {
	requestID := newID()
	fail := func(err error) { writeNativeDeviceOperationError(w, r, requestID, err) }
	identity, err := currentNativeDeviceWriteIdentity(true)
	if err != nil {
		fail(err)
		return
	}
	key, err := nativeDeviceWriteKey(r)
	if err != nil {
		fail(err)
		return
	}
	body, err := nativeDeviceWriteBody(w, r)
	if err != nil {
		fail(err)
		return
	}
	result, err := registerGatewayChildren(r.Context(), identity, key, body, requestID)
	if err != nil {
		fail(mapNativeGatewayMembershipError(mapNativeDeviceWriteError(err)))
		return
	}
	writeNativeDeviceMutationResponse(w, result)
}

func registerGatewayChildren(ctx context.Context, identity nativeDeviceWriteIdentity, key string, body []byte, requestID string) (*metadataWriteResponse, error) {
	children, err := decodeNewGatewayChildren(body)
	if err != nil {
		return nil, err
	}
	gateway := *children[0].membership.GatewayID
	provider := os.Getenv("TP_GATEWAY_RUNTIME_PROVIDER_ID")
	deployment := os.Getenv("TP_SOURCE_DEPLOYMENT_ID")
	if deployment == "" || provider != uuid.NewSHA1(uuid.NameSpaceOID, []byte("thingspanel/community/runtime/"+deployment)).String() {
		return nil, &errs.Error{Code: errs.Unavailable, Message: "gateway runtime provider unavailable"}
	}
	canonical, err := canonicalNativeWriteBody(body)
	if err != nil {
		return nil, err
	}
	cmd := metadataWriteCommand{TenantID: identity.tenantID, SubjectID: identity.subjectID, Operation: "registerGatewayChildren", Method: http.MethodPost, Path: "/api/v2/gateway-child-registrations", Key: key, RequestID: requestID, CanonicalBody: canonical}
	result, err := runMetadataWriteTx(ctx, cmd, func(tx dbx.Tx) (metadataWriteResponse, metadataWriteAudit, error) {
		var empty metadataWriteResponse
		var audit metadataWriteAudit
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('device-gateway-tree:' || $1::text,72311028))`, identity.tenantID); err != nil {
			return empty, audit, err
		}
		var ready bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM devices d JOIN device_access_bindings b ON d.id=b.device_id AND d.tenant_id=b.tenant_id WHERE d.tenant_id=$1 AND d.id=$2 AND d.deleted_at IS NULL AND d.device_kind='gateway' AND d.administrative_state='enabled' AND d.activation_state='active' AND b.runtime_namespace='community' AND b.runtime_provider_id=$3 AND b.runtime_external_id=d.id::text FOR SHARE OF d,b)`, identity.tenantID, gateway, provider).Scan(&ready); err != nil {
			return empty, audit, err
		}
		if !ready {
			return empty, audit, &errs.Error{Code: errs.NotFound, Message: "active gateway not found"}
		}
		var items []gatewayAttachment
		for _, child := range children {
			id := uuid.NewString()
			_, _, err := createNativeDeviceTx(ctx, tx, identity, id, child.input, requestID, nil)
			if err != nil {
				return empty, audit, err
			}
			dev, err := loadNativeDeviceEncoreTx(ctx, tx, identity.tenantID, id)
			if err != nil {
				return empty, audit, err
			}
			tag, err := nativeGatewayMembershipETag(NativeGatewayMembership{SubdeviceID: id, ResourceVersion: dev.ResourceVersion})
			if err != nil {
				return empty, audit, err
			}
			items = append(items, gatewayAttachment{id, tag, child.membership})
		}
		response, audit, err := applyGatewayBatchTx(ctx, tx, identity, cmd, gateway, items)
		if err != nil {
			return empty, audit, err
		}
		for _, item := range items {
			if _, err := tx.Exec(ctx, `UPDATE device_access_bindings SET runtime_provider_id=$3,runtime_namespace='community',runtime_external_id=$2 WHERE tenant_id=$1 AND device_id=$2`, identity.tenantID, item.id, provider); err != nil {
				return empty, audit, err
			}
			if _, err := tx.Exec(ctx, `UPDATE device_runtime_outbox SET desired=desired||'{"registerChild":true}'::jsonb WHERE tenant_id=$1 AND device_id=$2 AND kind='gateway_binding'`, identity.tenantID, item.id); err != nil {
				return empty, audit, err
			}
		}
		return response, audit, nil
	})
	if err == nil && result != nil && !result.Replayed {
		wakeRuntimeOutbox()
	}
	return result, err
}
