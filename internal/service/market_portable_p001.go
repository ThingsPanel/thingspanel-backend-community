package service

// A deliberately narrow, opt-in portable service profile for T001. The native
// model contract and ordinary protocol template path are unchanged. P001 is a
// managed service, not a MQTT protocol dependency. Only a fixed, read-only
// APsystems EZ1 shape is portable; no arbitrary provider or credential.
import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/netip"
	"net/url"
	"reflect"
	"strconv"
	"strings"

	"project/internal/model"
	"project/internal/plugininstall"
	"project/internal/query"
	"project/internal/repo"
	"project/pkg/errcode"
	"project/pkg/global"
	"project/pkg/utils"
)

const portableP001Key = "portable_http_service_v1"
const portableP001Profile = "apsystems-ez1-pv-v1"
const portableP001Version = "1.0.1"
const portableP001Plugin = "http-poll"
const portableP001Path = "/getOutputData"

var errPortableP001 = errors.New("unsupported portable HTTP service configuration")

type portableP001Field struct {
	Key      string   `json:"key"`
	Path     string   `json:"path,omitempty"`
	SumPaths []string `json:"sum_paths,omitempty"`
	Scale    float64  `json:"scale"`
	Offset   float64  `json:"offset"`
	Unit     string   `json:"unit"`
	Required bool     `json:"required"`
}
type portableP001Poll struct {
	IntervalSeconds int                 `json:"interval_seconds"`
	RecordsPath     string              `json:"records_path"`
	DeviceIDPath    string              `json:"device_id_path"`
	SuccessPath     string              `json:"success_path"`
	SuccessValue    string              `json:"success_value"`
	Fields          []portableP001Field `json:"fields"`
}
type portableP001Descriptor struct {
	Profile      string           `json:"profile"`
	PluginID     string           `json:"plugin_id"`
	MinVersion   string           `json:"min_version"`
	Method       string           `json:"method"`
	EndpointPath string           `json:"endpoint_path"`
	PollConfig   portableP001Poll `json:"poll_config"`
}
type sourceP001Poll struct {
	Endpoint string `json:"endpoint"`
	Auth     struct {
		Type string `json:"type"`
	} `json:"auth"`
	portableP001Poll
}

func fixedPortableP001Fields() []portableP001Field {
	return []portableP001Field{
		{Key: "pv1_power", Path: "/data/p1", Scale: 1, Unit: "W", Required: true},
		{Key: "pv2_power", Path: "/data/p2", Scale: 1, Unit: "W", Required: true},
		{Key: "pv_power", SumPaths: []string{"/data/p1", "/data/p2"}, Scale: 1, Unit: "W", Required: true},
		{Key: "pv1_energy", Path: "/data/te1", Scale: 1, Unit: "kWh", Required: true},
		{Key: "pv2_energy", Path: "/data/te2", Scale: 1, Unit: "kWh", Required: true},
		{Key: "pv_energy", SumPaths: []string{"/data/te1", "/data/te2"}, Scale: 1, Unit: "kWh", Required: true},
	}
}

func canonicalPortableP001(interval int) portableP001Descriptor {
	return portableP001Descriptor{Profile: portableP001Profile, PluginID: portableP001Plugin, MinVersion: portableP001Version, Method: "GET", EndpointPath: portableP001Path,
		PollConfig: portableP001Poll{IntervalSeconds: interval, RecordsPath: "", DeviceIDPath: "/deviceId", SuccessPath: "/message", SuccessValue: "SUCCESS", Fields: fixedPortableP001Fields()}}
}

func strictPortableJSON(raw []byte, dst any) error {
	if len(raw) == 0 || len(raw) > 16384 {
		return errPortableP001
	}
	d := json.NewDecoder(strings.NewReader(string(raw)))
	d.DisallowUnknownFields()
	if d.Decode(dst) != nil || d.Decode(new(any)) != io.EOF {
		return errPortableP001
	}
	return nil
}

func sourcePortableP001(voucher string) (portableP001Descriptor, error) {
	var v struct {
		PollConfig json.RawMessage `json:"poll_config"`
		AuthType   string          `json:"auth_type,omitempty"`
	}
	if strictPortableJSON([]byte(voucher), &v) != nil || (v.AuthType != "" && v.AuthType != "none") {
		return portableP001Descriptor{}, errPortableP001
	}
	raw := []byte(v.PollConfig)
	if len(raw) > 0 && raw[0] == '"' {
		var text string
		if json.Unmarshal(raw, &text) != nil {
			return portableP001Descriptor{}, errPortableP001
		}
		raw = []byte(text)
	}
	var source sourceP001Poll
	if strictPortableJSON(raw, &source) != nil || source.Auth.Type != "none" || source.IntervalSeconds < 5 || source.IntervalSeconds > 3600 {
		return portableP001Descriptor{}, errPortableP001
	}
	u, e := url.Parse(source.Endpoint)
	if e != nil || u == nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" || u.ForceQuery || u.EscapedPath() != portableP001Path {
		return portableP001Descriptor{}, errPortableP001
	}
	d := canonicalPortableP001(source.IntervalSeconds)
	if !reflect.DeepEqual(source.portableP001Poll, d.PollConfig) {
		return portableP001Descriptor{}, errPortableP001
	}
	// The origin and its port are discarded. Only the fixed mapping is returned.
	return d, nil
}

func parsePortableP001Descriptor(value any) (portableP001Descriptor, error) {
	var d portableP001Descriptor
	raw, e := json.Marshal(value)
	if e != nil || strictPortableJSON(raw, &d) != nil || d.PollConfig.IntervalSeconds < 5 || d.PollConfig.IntervalSeconds > 3600 || !reflect.DeepEqual(d, canonicalPortableP001(d.PollConfig.IntervalSeconds)) {
		return portableP001Descriptor{}, errPortableP001
	}
	return d, nil
}

func validatePortableP001NativeModel(definition map[string]json.RawMessage) error {
	dep, e := decodeNativeMarketDependency(definition)
	if e != nil || len(dep.Assets) != 0 {
		return errPortableP001
	}
	var m struct {
		Fields []struct {
			Identifier string `json:"identifier"`
			Kind       string `json:"kind"`
			Unit       string `json:"unit"`
			ValueType  struct {
				Kind string `json:"kind"`
			} `json:"valueType"`
			Access struct{ Read, Write, Observe *bool } `json:"access"`
		} `json:"fields"`
	}
	if json.Unmarshal(dep.Model, &m) != nil || len(m.Fields) != len(fixedPortableP001Fields()) {
		return errPortableP001
	}
	units := map[string]string{}
	for _, f := range fixedPortableP001Fields() {
		units[f.Key] = f.Unit
	}
	for _, f := range m.Fields {
		unit, ok := units[f.Identifier]
		if !ok || unit != f.Unit || f.Kind != "TELEMETRY" || f.ValueType.Kind != "NUMBER" ||
			f.Access.Read == nil || !*f.Access.Read || f.Access.Write == nil || *f.Access.Write || f.Access.Observe == nil || !*f.Access.Observe {
			return errPortableP001
		}
		delete(units, f.Identifier)
	}
	var resources map[string]json.RawMessage
	if json.Unmarshal(dep.Resources, &resources) != nil || string(resources["webChartConfig"]) != "null" || string(resources["appChartConfig"]) != "null" {
		return errPortableP001
	}
	return nil
}

func portableP001Dependency() model.PluginDependency {
	return model.PluginDependency{PluginName: portableP001Plugin, PluginType: "service", MinVersion: portableP001Version, Required: true}
}

func loadPortableP001Installation(ctx context.Context) (plugininstall.Installation, error) {
	var row plugininstall.Installation
	if global.DB == nil {
		return row, errPortableP001
	}
	e := global.DB.WithContext(ctx).Where("tenant_id=? AND plugin_id=? AND state=? AND desired=? AND catalog_version=? AND health=? AND generation>0",
		plugininstall.PlatformTenantID, portableP001Plugin, plugininstall.StateEnabled, plugininstall.DesiredEnabled, portableP001Version, "ok").First(&row).Error
	if e != nil {
		return row, errPortableP001
	}
	return row, nil
}

func applyPortableP001Publish(ctx context.Context, req model.PublishToMarketReq, dc *model.DeviceConfig, target *model.PublishTemplateReq) error {
	// The reserved key may not be republished from arbitrary template metadata.
	if target == nil || target.DeviceConfig == nil {
		return errPortableP001
	}
	if req.PortableServiceAccessID == "" {
		if _, exists := target.DeviceConfig.AdditionalInfo[portableP001Key]; exists {
			return errPortableP001
		}
		if dc != nil && dc.DeviceType == "1" && ptrStr(dc.ProtocolType) == "MQTT" && ptrStr(dc.DeviceConnType) == "B" {
			linked, e := repo.ConfigHasLinkedServicePlugin(ctx, global.DB, dc.TenantID, dc.ID, portableP001Plugin)
			if e != nil || linked {
				return errPortableP001
			}
		}
		return nil
	}
	if dc == nil || dc.TenantID == "" || dc.DeviceType != "1" || ptrStr(dc.ProtocolType) != "MQTT" || ptrStr(dc.DeviceConnType) != "B" || target.CoverURL != "" || target.DeviceConfig.ImageURL != "" || ptrStr(target.NativeCoverURL) != "" {
		return errPortableP001
	}
	// The owning tenant/config must already have an actual linked active device
	// for this service access. Never select an access by a global guessed name.
	d := query.Device
	count, e := d.WithContext(ctx).Where(d.TenantID.Eq(dc.TenantID), d.DeviceConfigID.Eq(dc.ID), d.ServiceAccessID.Eq(req.PortableServiceAccessID), d.ActivateFlag.Eq("active"), d.IsEnabled.Eq("enabled")).Count()
	if e != nil || count == 0 {
		return errPortableP001
	}
	a := query.ServiceAccess
	access, e := a.WithContext(ctx).Where(a.ID.Eq(req.PortableServiceAccessID), a.TenantID.Eq(dc.TenantID)).First()
	if e != nil || access == nil {
		return errPortableP001
	}
	p := query.ServicePlugin
	plug, e := p.WithContext(ctx).Where(p.ID.Eq(access.ServicePluginID), p.ServiceIdentifier.Eq(portableP001Plugin), p.ServiceType.Eq(2)).First()
	if e != nil || plug == nil {
		return errPortableP001
	}
	if _, e = loadPortableP001Installation(ctx); e != nil {
		return errPortableP001
	}
	desc, e := sourcePortableP001(access.Voucher)
	definitionRaw, marshalErr := json.Marshal(target.TemplateDefinition)
	definition, decodeErr := decodeMarketTemplateDefinition(definitionRaw)
	if e != nil || marshalErr != nil || decodeErr != nil || validatePortableP001NativeModel(definition) != nil {
		return errPortableP001
	}
	// No source device metadata, local URLs, runtime config, credentials or instance
	// ID travel in the portable service portion. Preserve native model envelope.
	target.DeviceConfig.Name = "APsystems EZ1 read-only"
	target.DeviceConfig.ProtocolConfig = nil
	target.DeviceConfig.OtherConfig = nil
	target.DeviceConfig.AutoRegister = 0
	target.DeviceConfig.VoucherType = "ACCESSTOKEN"
	target.DeviceConfig.AdditionalInfo = map[string]interface{}{portableP001Key: desc}
	target.PluginDependencies = []model.PluginDependency{portableP001Dependency()}
	return nil
}

func validatePortableP001Import(full *model.MarketTemplateFullData) (bool, error) {
	if full == nil || full.DeviceConfig == nil {
		return false, nil
	}
	v, exists := full.DeviceConfig.AdditionalInfo[portableP001Key]
	if !exists {
		return false, nil
	}
	if _, e := parsePortableP001Descriptor(v); e != nil {
		return false, e
	}
	definition, e := decodeMarketTemplateDefinition(full.TemplateDefinition)
	if e != nil || validatePortableP001NativeModel(definition) != nil {
		return false, errPortableP001
	}
	if len(full.DeviceConfig.AdditionalInfo) != 1 || full.DeviceConfig.DeviceType != "1" || full.DeviceConfig.ProtocolType != "MQTT" || full.DeviceConfig.DeviceConnType != "B" || len(full.DeviceConfig.ProtocolConfig) != 0 || len(full.DeviceConfig.OtherConfig) != 0 || full.DeviceConfig.AutoRegister != 0 || full.DeviceConfig.VoucherType != "ACCESSTOKEN" || full.DeviceConfig.ImageURL != "" || full.CoverURL != "" || len(full.PluginDependencies) != 1 || full.PluginDependencies[0] != portableP001Dependency() {
		return false, errPortableP001
	}
	return true, nil
}

// The caller provides one exact owner-approved address/CIDR; it also must be
// covered by the *installed plugin's persisted administrator allowlist*. This
// backend does not make HTTP requests, and P001 still enforces runtime egress.
func portableP001Voucher(d portableP001Descriptor, endpoint, allowedCIDR, installedCIDRs string) (string, error) {
	if !reflect.DeepEqual(d, canonicalPortableP001(d.PollConfig.IntervalSeconds)) || d.PollConfig.IntervalSeconds < 5 || d.PollConfig.IntervalSeconds > 3600 {
		return "", errPortableP001
	}
	u, e := url.Parse(endpoint)
	if e != nil || u == nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.EscapedPath() != portableP001Path {
		return "", errPortableP001
	}
	ip, e := netip.ParseAddr(u.Hostname())
	if e != nil || ip.Is4In6() || ip.Zone() != "" || ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() || ip.IsLoopback() || !ip.IsGlobalUnicast() {
		return "", errPortableP001
	}
	if u.Port() != "" {
		if port, e := strconv.Atoi(u.Port()); e != nil || port < 1 || port > 65535 {
			return "", errPortableP001
		}
	}
	prefix, e := netip.ParsePrefix(allowedCIDR)
	if e != nil || prefix.Bits() != ip.BitLen() || prefix.Addr() != ip {
		return "", errPortableP001
	}
	matched := false
	for _, raw := range strings.Split(installedCIDRs, ",") {
		r, e := netip.ParsePrefix(strings.TrimSpace(raw))
		if e != nil || r.Bits() == 0 {
			return "", errPortableP001
		}
		if r.Contains(ip) {
			matched = true
		}
	}
	if !matched {
		return "", errPortableP001
	}
	poll := struct {
		Endpoint string            `json:"endpoint"`
		Auth     map[string]string `json:"auth"`
		portableP001Poll
	}{Endpoint: endpoint, Auth: map[string]string{"type": "none"}, portableP001Poll: d.PollConfig}
	raw, e := json.Marshal(map[string]any{"poll_config": poll})
	if e != nil {
		return "", errPortableP001
	}
	return string(raw), nil
}

// Remapping is an explicit second step after native template install. It does
// not auto-create an access at import, contact a device, or copy any identity.
func (*DeviceTemplate) CreatePortableHTTPServiceAccess(ctx context.Context, req model.CreatePortableHTTPServiceAccessReq, claims *utils.UserClaims, communityAuthorization string) (map[string]interface{}, error) {
	deny := func() (map[string]interface{}, error) {
		return nil, errcode.NewWithMessage(errcode.CodeParamError, "portable HTTP service requires a compatible installed P001, owner endpoint and explicit permitted CIDR")
	}
	if requireAccessClaims(claims) != nil || claims.Authority != "TENANT_ADMIN" || claims.Delegated || !validServiceAccessOperationKey(req.OperationKey) {
		return deny()
	}
	dc, e := query.DeviceConfig.WithContext(ctx).Where(query.DeviceConfig.ID.Eq(req.DeviceConfigID), query.DeviceConfig.TenantID.Eq(claims.TenantID)).First()
	if e != nil || dc == nil || dc.NativeThingModelID == nil || dc.NativeThingModelSnapshotID == nil || dc.DeviceTemplateID != nil || dc.DeviceType != "1" || ptrStr(dc.DeviceConnType) != "B" || ptrStr(dc.ProtocolType) != "MQTT" {
		return deny()
	}
	record, e := repo.FindCompleteNativeImportByConfig(ctx, claims.TenantID, dc.ID)
	if e != nil || record == nil || dc.NativeThingModelRevision == nil || record.LocalModelID == nil || record.LocalSnapshotID == nil || record.LocalRevision == nil ||
		*record.LocalModelID != *dc.NativeThingModelID || *record.LocalSnapshotID != *dc.NativeThingModelSnapshotID || *record.LocalRevision != *dc.NativeThingModelRevision {
		return deny()
	}
	native, e := newNativeMarketImportClient()
	if e != nil {
		return deny()
	}
	snap, e := native.readSnapshot(ctx, communityAuthorization, *dc.NativeThingModelID, *dc.NativeThingModelRevision)
	if e != nil || snap == nil || snap.SnapshotID != *dc.NativeThingModelSnapshotID {
		return deny()
	}
	dependency, e := buildMarketNativeThingModelDependency(snap)
	if e != nil {
		return deny()
	}
	raw, e := json.Marshal(dependency)
	if e != nil {
		return deny()
	}
	encoded, e := json.Marshal(string(raw))
	if e != nil {
		return deny()
	}
	if validatePortableP001NativeModel(map[string]json.RawMessage{"native_thing_model_encoding": json.RawMessage(`"raw-json-string-v1"`), "native_thing_model": encoded}) != nil {
		return deny()
	}
	desc, e := parsePortableP001Descriptor(parseJSON(ptrStr(dc.AdditionalInfo))[portableP001Key])
	if e != nil {
		return deny()
	}
	row, e := loadPortableP001Installation(ctx)
	if e != nil {
		return deny()
	}
	voucher, e := portableP001Voucher(desc, req.Endpoint, req.AuthorizedCIDR, row.PublicConfig()["HTTP_POLL_ALLOWED_CIDRS"])
	if e != nil {
		return deny()
	}
	p := query.ServicePlugin
	plug, e := p.WithContext(ctx).Where(p.ServiceIdentifier.Eq(portableP001Plugin), p.ServiceType.Eq(2)).First()
	if e != nil || plug == nil {
		return deny()
	}
	result, e := (&ServiceAccess{}).CreateAccessContext(ctx, &model.CreateAccessReq{OperationKey: req.OperationKey, Name: "APsystems EZ1 read-only", ServicePluginID: plug.ID, Voucher: voucher}, claims)
	if e != nil {
		return nil, e
	}
	return result, nil
}
