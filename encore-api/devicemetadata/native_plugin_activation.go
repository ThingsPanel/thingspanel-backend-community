package devicemetadata

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"

	"encore.app/internal/authz"
	"encore.app/internal/runtimeowner"
	"encore.app/l1-access/authn"
	"encore.app/pkg/dbx"
	"encore.dev"
	"encore.dev/beta/errs"
	"encore.dev/storage/sqldb"
	"github.com/google/uuid"
)

const pluginActivation = "device_activation"

type pluginApplication struct {
	Tenant     string `json:"tenantId"`
	Device     string `json:"deviceId"`
	Event      string `json:"eventId"`
	Generation int64  `json:"generation"`
	Digest     string `json:"contentDigest"`
}

type pluginDevice struct {
	app                                    pluginApplication
	target                                 runtimeowner.PluginTarget
	template, credential, operation, state string
	config, parameters                     json.RawMessage
	commands                               json.RawMessage
	reg, host                              string
	port, unit                             int
	version                                int64
	desired                                []byte
}

func authorizedValue(key, value string) bool {
	for _, entry := range strings.Split(os.Getenv(key), ",") {
		if value != "" && strings.TrimSpace(entry) == value {
			return true
		}
	}
	return false
}
func pluginProvider() string {
	deployment := os.Getenv("TP_SOURCE_DEPLOYMENT_ID")
	if deployment == "" {
		return ""
	}
	return uuid.NewSHA1(uuid.NameSpaceOID, []byte("thingspanel/community/runtime/"+deployment)).String()
}
func pluginTenant(protocol, tenant string) string {
	scope := "TP_MODBUS_PLUGIN_TENANTS"
	if protocol == "HTTP" {
		scope = "TP_HTTP_PLUGIN_TENANTS"
	}
	for _, raw := range strings.Split(os.Getenv(scope), ",") {
		raw = strings.TrimSpace(raw)
		if raw != "" && normalizePrincipalID(raw) == tenant {
			return raw
		}
	}
	return ""
}
func pluginDenied() error {
	return &errs.Error{Code: errs.FailedPrecondition, Message: "plugin configuration is not eligible for activation"}
}
func pluginMissing() error      { return &errs.Error{Code: errs.NotFound, Message: "device not found"} }
func pluginNoRows(e error) bool { return errors.Is(e, sql.ErrNoRows) || errors.Is(e, sqldb.ErrNoRows) }

func (d *pluginDevice) validate() error {
	t := &d.target
	var c struct {
		DeviceKind string
		Access     struct {
			Mode, Protocol, ProviderID string
			Parameters                 json.RawMessage
			OnlinePolicy               struct {
				Mode           string
				TimeoutSeconds int
			}
		}
	}
	var p struct {
		Reg          string `json:"reg_pkg"`
		Host         string
		Port, UnitID int
	}
	if json.Unmarshal(d.config, &c) != nil || json.Unmarshal(d.parameters, &p) != nil || c.Access.Mode != "protocol_connector" || c.DeviceKind != t.Kind ||
		t.Number == "" || len(t.Number) > 36 || strings.ContainsAny(t.Number, "+#/\x00") || pluginProvider() == "" {
		return pluginDenied()
	}
	t.Protocol = c.Access.Protocol
	if pluginTenant(t.Protocol, d.app.Tenant) == "" || !authorizedValue("TP_"+t.Protocol+"_PROVIDER_IDS", c.Access.ProviderID) {
		return pluginDenied()
	}
	switch c.Access.OnlinePolicy.Mode {
	case "activity":
		t.Timeout = c.Access.OnlinePolicy.TimeoutSeconds
	case "heartbeat":
		t.Heartbeat = c.Access.OnlinePolicy.TimeoutSeconds
	case "transport":
	default:
		return pluginDenied()
	}
	if t.Protocol == "HTTP" {
		if t.Kind != "standalone" || t.Parent != "" || d.credential == "" {
			return pluginDenied()
		}
		return nil
	}
	if t.Protocol != "MODBUS_TCP" && t.Protocol != "MODBUS_RTU" {
		return pluginDenied()
	}
	if t.Kind == "gateway" {
		if t.Parent != "" || len(p.Reg) < 8 || len(p.Reg) > 128 {
			return pluginDenied()
		}
		d.reg = p.Reg
		return nil
	}
	var commands struct{ CommandRawList []json.RawMessage }
	if json.Unmarshal(c.Access.Parameters, &commands) != nil || len(commands.CommandRawList) < 1 || len(commands.CommandRawList) > 64 {
		return pluginDenied()
	}
	d.commands = c.Access.Parameters
	if t.Kind == "subdevice" {
		a, e := strconv.Atoi(t.Address)
		if e != nil || a < 1 || a > 247 || strconv.Itoa(a) != t.Address || t.Parent == "" {
			return pluginDenied()
		}
		return nil
	}
	ip := net.ParseIP(p.Host)
	if t.Kind != "standalone" || t.Protocol != "MODBUS_TCP" || t.Parent != "" || ip == nil || !ip.IsPrivate() ||
		p.Port < 1 || p.Port > 65535 || p.UnitID < 1 || p.UnitID > 247 ||
		!authorizedValue("TP_MODBUS_DIRECT_ALLOWED_TENANTS", d.app.Tenant) ||
		!authorizedValue("TP_MODBUS_DIRECT_ALLOWED_TARGETS", net.JoinHostPort(p.Host, strconv.Itoa(p.Port))) {
		return pluginDenied()
	}
	d.host, d.port, d.unit = p.Host, p.Port, p.UnitID
	return nil
}

// The outbox contains no registration packets, vouchers or template secrets.
// Recompute under the device/binding locks before releasing a configuration
// and again before accepting an ACK, including after an applied replay.
func (d *pluginDevice) intent() ([]byte, error) {
	snapshot, err := json.Marshal(map[string]any{
		"configuration": d.config, "parameters": d.parameters, "gatewayId": d.target.Parent,
		"address": d.target.Address, "deviceNumber": d.target.Number, "templateId": d.template,
		"credentialId": d.credential, "provider": pluginProvider(),
	})
	if err != nil {
		return nil, err
	}
	_, hash, err := canonicalRuntimeConfiguration(snapshot)
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{"deviceId": d.app.Device, "tenantId": d.app.Tenant, "configurationGeneration": d.app.Generation,
		"configurationDigest": hash, "desiredActivationState": "active", "protocol": d.target.Protocol})
}

func loadPluginDevice(ctx context.Context, tx dbx.Tx, tenant, id string, forActivation bool) (*pluginDevice, error) {
	d := &pluginDevice{app: pluginApplication{Tenant: tenant, Device: id}}
	t := &d.target
	t.ID = id
	var enabled, templateEnabled, activation string
	var model json.RawMessage
	err := tx.QueryRow(ctx, `SELECT d.name,d.device_number,d.device_kind,d.resource_version,d.administrative_state,d.activation_state,
 b.configuration_generation,b.device_parameters,t.id::text,t.configuration,t.administrative_state,t.configuration->'model',
 COALESCE(g.gateway_device_id::text,''),COALESCE(g.subdevice_address,'')
 FROM devices d JOIN device_access_bindings b ON b.tenant_id=d.tenant_id AND b.device_id=d.id
 JOIN device_access_templates t ON t.tenant_id=d.tenant_id AND t.id=b.template_id AND t.deleted_at IS NULL
 LEFT JOIN gateway_memberships g ON g.tenant_id=d.tenant_id AND g.child_device_id=d.id
 WHERE d.tenant_id=$1 AND d.id=$2 AND d.deleted_at IS NULL AND b.service_instance_id IS NULL
 AND (b.runtime_provider_id IS NULL OR (b.runtime_provider_id::text=$3 AND b.runtime_namespace='community' AND b.runtime_external_id=d.id::text))
 FOR UPDATE OF d,b FOR SHARE OF t`, tenant, id, pluginProvider()).Scan(&t.Name, &t.Number, &t.Kind, &d.version, &enabled, &activation,
		&d.app.Generation, &d.parameters, &d.template, &d.config, &templateEnabled, &model, &t.Parent, &t.Address)
	if pluginNoRows(err) {
		return nil, pluginMissing()
	}
	if err != nil {
		return nil, err
	}
	if enabled != "enabled" || templateEnabled != "enabled" {
		return nil, pluginDenied()
	}
	if accessProtocol(d.config) == "HTTP" {
		err = tx.QueryRow(ctx, `SELECT id::text FROM device_credentials WHERE tenant_id=$1 AND device_id=$2 AND purpose='device_access'
    AND kind='token' AND status IN ('active','pending') AND (expires_at IS NULL OR expires_at>NOW())
    ORDER BY (status='active') DESC,created_at,id LIMIT 1 FOR SHARE`, tenant, id).Scan(&d.credential)
		if pluginNoRows(err) {
			return nil, pluginDenied()
		}
		if err != nil {
			return nil, err
		}
	}
	if err = d.validate(); err != nil {
		return nil, err
	}
	if len(model) > 0 && string(model) != "null" {
		v, e := resolveAccessTemplateModelBindingTx(ctx, tx, tenant, model)
		if e != nil {
			return nil, e
		}
		if v != nil {
			t.ModelID = v.ModelID
			t.SnapshotID = v.SnapshotID
			t.Revision = int(v.PublishedRevision)
		}
	}
	current, err := d.intent()
	if err != nil {
		return nil, err
	}
	var event, op, state string
	err = tx.QueryRow(ctx, `SELECT o.id::text,o.operation_id::text,o.desired,o.state FROM device_runtime_outbox o
 JOIN metadata_operations m ON m.tenant_id=o.tenant_id AND m.id=o.operation_id
 WHERE o.tenant_id=$1 AND o.device_id=$2 AND o.generation=$3 AND o.kind='device_activation'
 AND ((o.state='pending' AND m.state='pending') OR (o.state='applied' AND m.state='succeeded'))`, tenant, id, d.app.Generation).Scan(&event, &op, &d.desired, &state)
	if err != nil && !pluginNoRows(err) {
		return nil, err
	}
	hash, err := runtimeDesiredDigest(current)
	if err != nil {
		return nil, err
	}
	if event != "" {
		digest, e := runtimeDesiredDigest(d.desired)
		if e != nil {
			return nil, e
		}
		if digest == hash && (state != "applied" || activation == "active") {
			d.app.Event, d.operation, d.state, d.app.Digest = event, op, state, digest
			t.Generation, t.Event, t.Digest = d.app.Generation, event, digest
		}
	}
	if !forActivation && d.app.Event == "" {
		return nil, pluginDenied()
	}
	return d, nil
}

//encore:api auth raw method=POST path=/api/v2/devices/:deviceID/activations
func (s *Service) ActivateDevice(w http.ResponseWriter, r *http.Request) {
	req := newID()
	fail := func(err error) { writeNativeDeviceMutationError(w, r, req, err, false) }
	identity, err := currentNativeDeviceWriteIdentity(false)
	if err != nil {
		fail(err)
		return
	}
	if !authz.Can(authn.CurrentData(), "device", "activate") {
		fail(&errs.Error{Code: errs.PermissionDenied, Message: "device activation is not permitted"})
		return
	}
	id, err := nativeReadUUID(encore.CurrentRequest().PathParams.Get("deviceID"))
	if err != nil {
		fail(err)
		return
	}
	if !identity.permits(id) {
		fail(pluginMissing())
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
	fields, err := strictJSONObject(body)
	var expected int64
	if err != nil || len(fields) != 1 || json.Unmarshal(fields["expectedResourceVersion"], &expected) != nil || expected < 1 || expected > 9007199254740991 {
		fail(invalid("expectedResourceVersion", "a positive current device version is required"))
		return
	}
	canonical, _ := canonicalNativeWriteBody(body)
	path := "/api/v2/devices/" + id + "/activations"
	tenant := identity.tenantID
	cmd := metadataWriteCommand{TenantID: tenant, SubjectID: identity.subjectID, Operation: "activateDevice", Method: "POST", Path: path, Key: key, RequestID: req, CanonicalBody: canonical}
	result, err := runMetadataWriteTx(r.Context(), cmd, func(tx dbx.Tx) (metadataWriteResponse, metadataWriteAudit, error) {
		ctx := r.Context()
		var response metadataWriteResponse
		var audit metadataWriteAudit
		// ACKs and gateway shutdown lock the parent first. Recheck the edge
		// after locking the child in case it moved during this lookup.
		var parentID string
		e := tx.QueryRow(ctx, `SELECT COALESCE((SELECT gateway_device_id::text
			FROM gateway_memberships WHERE tenant_id=$1 AND child_device_id=$2),'')`, tenant, id).Scan(&parentID)
		if e != nil {
			return response, audit, e
		}
		var parent *pluginDevice
		if parentID != "" {
			if !identity.permits(parentID) {
				return response, audit, pluginMissing()
			}
			parent, e = loadPluginDevice(ctx, tx, tenant, parentID, false)
			if e != nil {
				return response, audit, e
			}
		}
		d, e := loadPluginDevice(ctx, tx, tenant, id, true)
		if e != nil {
			return response, audit, e
		}
		if d.version != expected {
			return response, audit, nativeDeviceConflict("device version changed")
		}
		if d.target.Parent != parentID || parent != nil && (parent.target.Kind != "gateway" || parent.target.Protocol != d.target.Protocol) {
			return response, audit, pluginDenied()
		}
		after := expected
		if d.operation == "" {
			d.app.Generation++
			after++
			desired, e := d.intent()
			if e != nil {
				return response, audit, e
			}
			if e = cancelPluginActivation(ctx, tx, tenant, id); e != nil {
				return response, audit, e
			}
			digest := operationRequestDigest("POST", path, "", canonical)
			d.operation, e = createDeviceOperationTx(ctx, tx, tenant, identity.subjectID, pluginActivation, id, cmd.Operation, req, digest, nil)
			if e != nil {
				return response, audit, e
			}
			if _, e = tx.Exec(ctx, `UPDATE device_access_bindings SET configuration_generation=$3,updated_by=$4,updated_at=NOW()
       WHERE tenant_id=$1 AND device_id=$2`, tenant, id, d.app.Generation, identity.subjectID); e != nil {
				return response, audit, e
			}
			if _, e = tx.Exec(ctx, `UPDATE devices SET resource_version=resource_version+1,updated_at=NOW(),updated_by=$3,
       activation_state='inactive',activation_time_source='not_activated',activated_at=NULL WHERE tenant_id=$1 AND id=$2`, tenant, id, identity.subjectID); e != nil {
				return response, audit, e
			}
			if e = enqueueDeviceRuntimeTx(ctx, tx, tenant, id, d.operation, pluginActivation, d.app.Generation, json.RawMessage(desired)); e != nil {
				return response, audit, e
			}
		}
		op, e := loadNativeOperationEncoreTx(ctx, tx, tenant, d.operation)
		if e != nil {
			return response, audit, e
		}
		response, e = operationAcceptedResponse(op, d.operation, req, "")
		return response, metadataWriteAudit{ResourceKind: "device", ResourceID: id, BeforeVersion: &expected, AfterVersion: &after, RedactedChanges: json.RawMessage(`{"desiredActivationState":"active"}`)}, e
	})
	if err != nil {
		fail(mapNativeDeviceWriteError(err))
		return
	}
	writeNativeDeviceMutationResponse(w, result)
}

func cancelPluginActivation(ctx context.Context, tx dbx.Tx, tenant, id string) error {
	_, err := tx.Exec(ctx, `UPDATE metadata_operations SET state='cancelled',finished_at=NOW(),updated_by='runtime'
 WHERE tenant_id=$1 AND resource_id=$2 AND kind='device_activation' AND state='pending'`, tenant, id)
	return err
}
