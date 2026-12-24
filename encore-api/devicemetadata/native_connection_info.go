package devicemetadata

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"

	"encore.app/internal/communityclient"
	"encore.app/internal/nativehttp"
	"encore.app/platformconfig"
	"encore.dev"
	"encore.dev/beta/errs"
	"time"
)

// connectionInfoEndpointEnv names the device-facing endpoint operators publish to
// devices (for example mqtts://iot.example.com:8883). It is deployment
// configuration, not device data, so an unset value is reported as null rather
// than guessed. Secrets and authentication packets are never part of this answer.
const connectionInfoEndpointEnv = "TP_DEVICE_CONNECTION_ENDPOINT"

type NativeConnectionInfo struct {
	LoginRequirements []platformconfig.LoginRequirement `json:"loginRequirements,omitempty"`
	ManagedMQTTLogin  bool                              `json:"managedMqttLogin"`
	MQTTTopics        *communityclient.ConnectionTopics `json:"mqttTopics,omitempty"`
	ImportedAccess    *NativeImportedAccess             `json:"importedAccess,omitempty"`
	DeviceID          string                            `json:"deviceId"`
	Protocol          string                            `json:"protocol"`
	Endpoint          *string                           `json:"endpoint"`
	ClientIdentifier  *string                           `json:"clientIdentifier"`
	GatewayID         *string                           `json:"gatewayId"`
	ObservedAt        *string                           `json:"observedAt"`
}

type NativeConnectionInfoResponse struct {
	Data NativeConnectionInfo `json:"data"`
	Meta RequestMeta          `json:"meta"`
}

// accessProtocol finds the protocol in either the template's current configuration
// ({"access":{"protocol":...}}) or a direct-access object ({"protocol":...}).
func accessProtocol(documents ...[]byte) string {
	protocol, _ := connectionAccess(documents...)
	return protocol
}

func connectionAccess(documents ...[]byte) (string, bool) {
	type fields struct {
		Protocol  string `json:"protocol"`
		Mode      string `json:"mode"`
		Direction string `json:"connectionDirection"`
	}
	for _, raw := range documents {
		var doc struct {
			fields
			Access *fields `json:"access"`
		}
		if len(raw) == 0 || json.Unmarshal(raw, &doc) != nil {
			continue
		}
		access := doc.fields
		if strings.TrimSpace(access.Protocol) == "" && doc.Access != nil {
			access = *doc.Access
		}
		if protocol := strings.TrimSpace(access.Protocol); protocol != "" {
			return protocol, strings.EqualFold(protocol, "mqtt") && access.Mode == "direct" && (access.Direction == "" || access.Direction == "device_to_platform")
		}
	}
	return "", false
}

func readNativeConnectionInfo(ctx context.Context, identity nativeDeviceReadIdentity, deviceID, requestID string) (*NativeConnectionInfoResponse, error) {
	if !identity.permits(deviceID) {
		return nil, &errs.Error{Code: errs.NotFound, Message: "device not found"}
	}
	tx, err := beginTenantGroupTx(ctx, identity.tenantID, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, wrapDBErr(err, "read device connection info failed")
	}
	defer tx.Rollback()
	device, err := getNativeDeviceRecordTx(ctx, tx, identity.tenantID, deviceID)
	if err != nil {
		return nil, err
	}
	origin, err := scanNativeImportedAccess(tx.QueryRowContext(ctx, nativeImportedAccessQuery, identity.tenantID, deviceID))
	if err != nil {
		return nil, err
	}
	if origin != nil {
		protocol := "unknown"
		if origin.Protocol != nil && strings.TrimSpace(*origin.Protocol) != "" {
			protocol = *origin.Protocol
		}
		// Source endpoints have not been verified by this import. In particular a
		// global MQTT endpoint is not evidence for CTWING/HTTP/Modbus devices.
		info := NativeConnectionInfo{DeviceID: deviceID, Protocol: protocol, GatewayID: device.GatewayID, ImportedAccess: origin}
		deployment := os.Getenv("TP_SOURCE_DEPLOYMENT_ID")
		if deployment != "" && identity.rawTenant != "" && origin.SourceOwner == "community" && origin.SourceTemplateID != nil && origin.ServiceAccessID == nil && origin.SourceDeviceID == deviceID && device.GatewayID == nil && (device.DeviceKind == "standalone" || device.DeviceKind == "gateway") && protocol != "unknown" && !strings.EqualFold(protocol, "mqtt") {
			var verified bool
			err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM imported_device_origins WHERE tenant_id=$1 AND device_id=$2 AND source_tenant_id=$3 AND source_deployment_id=$4)`, identity.tenantID, deviceID, identity.rawTenant, deployment).Scan(&verified)
			if err != nil {
				return nil, wrapDBErr(err, "verify import source failed")
			}
			if verified {
				kind := "1"
				if device.DeviceKind == "gateway" {
					kind = "2"
				}
				if err = tx.Commit(); err != nil {
					return nil, wrapDBErr(err, "close connection snapshot failed")
				}
				lookup, cancel := context.WithTimeout(ctx, 3*time.Second)
				defer cancel()
				plugin, e := platformconfig.ReadConnectionPlugin(lookup, &platformconfig.ConnectionPluginRequest{Tenant: identity.rawTenant, Device: deviceID, Configuration: *origin.SourceTemplateID, Protocol: protocol, Kind: kind})
				if e == nil && plugin != nil {
					if plugin.Endpoint != "" {
						info.Endpoint = &plugin.Endpoint
					}
					info.LoginRequirements = plugin.Fields
				}
			}
		}
		return &NativeConnectionInfoResponse{Data: info, Meta: RequestMeta{RequestID: requestID}}, nil
	}
	var direct, templateConfig []byte
	err = tx.QueryRowContext(ctx, `SELECT b.direct_access::text, t.configuration::text
		FROM device_access_bindings b
		LEFT JOIN device_access_templates t ON t.tenant_id=b.tenant_id AND t.id=b.template_id AND t.deleted_at IS NULL
		WHERE b.tenant_id=$1 AND b.device_id=$2`, identity.tenantID, deviceID).Scan(&direct, &templateConfig)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, wrapDBErr(err, "read device access binding failed")
	}
	protocol, directMQTT := connectionAccess(templateConfig, direct)
	if protocol == "" {
		return nil, &errs.Error{Code: errs.NotFound, Message: "device access is not configured"}
	}
	managed := directMQTT && (device.DeviceKind == "standalone" || device.DeviceKind == "gateway") && device.GatewayID == nil
	info := NativeConnectionInfo{DeviceID: deviceID, Protocol: protocol, GatewayID: device.GatewayID, ManagedMQTTLogin: managed}
	if endpoint := strings.TrimSpace(os.Getenv(connectionInfoEndpointEnv)); managed && endpoint != "" && len(endpoint) <= 1024 {
		info.Endpoint = &endpoint
	}
	if managed && device.DeviceKind == "standalone" {
		reason := "owner_unavailable"
		info.MQTTTopics = &communityclient.ConnectionTopics{Reason: &reason, Items: []communityclient.ConnectionTopic{}}
		if runtimeID, e := resolveRuntimeDeviceID(device.RuntimeRef, deviceID); e == nil {
			if topics, e := readBrokerTopics(ctx, identity, runtimeID); e == nil {
				info.MQTTTopics = topics
			}
		}
	} else {
		reason := "unsupported_access"
		info.MQTTTopics = &communityclient.ConnectionTopics{Reason: &reason, Items: []communityclient.ConnectionTopic{}}
	}
	return &NativeConnectionInfoResponse{Data: info, Meta: RequestMeta{RequestID: requestID}}, nil
}

//encore:api auth raw method=GET path=/api/v2/devices/:deviceID/connection-info
func (s *Service) GetNativeDeviceConnectionInfo(w http.ResponseWriter, r *http.Request) {
	requestID := newID()
	identity, err := currentNativeDeviceReadIdentity()
	if err != nil {
		nativehttp.WriteProblem(w, requestID, r.URL.Path, err, 0, false)
		return
	}
	if _, err := parseNativeReadValues(r, nil); err != nil {
		nativehttp.WriteProblem(w, requestID, r.URL.Path, err, 0, false)
		return
	}
	deviceID, err := nativeReadUUID(encore.CurrentRequest().PathParams.Get("deviceID"))
	if err != nil {
		nativehttp.WriteProblem(w, requestID, r.URL.Path, err, 0, false)
		return
	}
	response, err := readNativeConnectionInfo(nativeRuntimeReadContext(r), identity, deviceID, requestID)
	if err != nil {
		nativehttp.WriteProblem(w, requestID, r.URL.Path, err, 0, false)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	nativehttp.WriteJSON(w, requestID, r.URL.Path, http.StatusOK, "", response)
}

func readBrokerTopics(ctx context.Context, identity nativeDeviceReadIdentity, device string) (*communityclient.ConnectionTopics, error) {
	tenant := identity.rawTenant
	if os.Getenv("TP_MQTT_INPUT_PROFILE") != "ingress_v1" || !communityclient.HasAuthenticatedRead(ctx) || tenant == "" || normalizePrincipalID(tenant) != identity.tenantID || device == "" {
		return nil, errBrokerEvidence
	}
	raw, err := brokerEvidenceRequest(ctx, "/v1/runtime/connection-topics", map[string]string{"tenant": tenant, "device": device}, 64<<10)
	var out struct {
		Tenant, Device string
		Topics         *communityclient.ConnectionTopics
	}
	if err != nil || json.Unmarshal(raw, &out) != nil || out.Tenant != tenant || out.Device != device || out.Topics == nil {
		return nil, errBrokerEvidence
	}
	topics := out.Topics
	if !topics.Available {
		if topics.Reason == nil || len(topics.Items) > 0 {
			return nil, errBrokerEvidence
		}
		return topics, nil
	}
	if topics.MappingVersion == nil || *topics.MappingVersion != "standard-v1" || len(topics.Items) == 0 {
		return nil, errBrokerEvidence
	}
	for _, item := range topics.Items {
		if item.Topic == "" || item.Purpose == "" || (item.Direction != "publish" && item.Direction != "subscribe") {
			return nil, errBrokerEvidence
		}
	}
	return topics, nil
}
