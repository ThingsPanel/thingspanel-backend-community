package service

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"project/internal/model"
	"project/internal/plugininstall"
	"project/pkg/global"
)

func sourceFixture(t *testing.T, endpoint string) string {
	t.Helper()
	p := map[string]any{"endpoint": endpoint, "auth": map[string]string{"type": "none"}}
	raw, _ := json.Marshal(canonicalPortableP001(15).PollConfig)
	var fields map[string]any
	if json.Unmarshal(raw, &fields) != nil {
		t.Fatal("fixture")
	}
	for k, v := range fields {
		p[k] = v
	}
	raw, _ = json.Marshal(map[string]any{"poll_config": p})
	return string(raw)
}

func TestPortableP001SourceAllowsOnlyExactNonsecretProfile(t *testing.T) {
	origin := "http://192.0.2.3:8050/getOutputData"
	src := sourceFixture(t, origin)
	d, e := sourcePortableP001(src)
	if e != nil || !reflect.DeepEqual(d, canonicalPortableP001(15)) {
		t.Fatalf("valid source rejected: %v, %+v", e, d)
	}
	encoded, _ := json.Marshal(d)
	if strings.Contains(string(encoded), "192.0.2.3") || strings.Contains(string(encoded), "8050") || strings.Contains(string(encoded), "http://") {
		t.Fatal("origin leaked")
	}
	for _, bad := range []string{
		sourceFixture(t, "http://user:secret@192.0.2.3/getOutputData"),
		sourceFixture(t, "http://192.0.2.3/getOutputData?token=secret"),
		sourceFixture(t, "http://192.0.2.3/getOutputData#private"),
		sourceFixture(t, "http://192.0.2.3/setPower"),
		strings.Replace(src, `"type":"none"`, `"type":"bearer","token":"private"`, 1),
		strings.Replace(src, `"pv1_power"`, `"private_identifier"`, 1),
		strings.Replace(src, `"device_id_path":"/deviceId"`, `"device_id_path":"/deviceId","static_device_id":"private-device"`, 1),
		strings.Replace(src, `"poll_config":`, `"auth_token":"secret","poll_config":`, 1),
	} {
		if _, e := sourcePortableP001(bad); e == nil {
			t.Fatal("malicious/nonportable source accepted")
		}
	}
}

func TestPortableP001ValidatesExactImportDescriptorAndDependency(t *testing.T) {
	d := canonicalPortableP001(15)
	p := portableP001Dependency()
	var fields []map[string]any
	for _, f := range fixedPortableP001Fields() {
		fields = append(fields, map[string]any{"identifier": f.Key, "unit": f.Unit, "kind": "TELEMETRY", "valueType": map[string]string{"kind": "NUMBER"}, "access": map[string]bool{"read": true, "write": false, "observe": true}})
	}
	modelRaw, _ := json.Marshal(map[string]any{"fields": fields})
	depRaw, _ := json.Marshal(model.MarketNativeThingModelDependency{Model: modelRaw, Resources: json.RawMessage(`{"webChartConfig":null,"appChartConfig":null}`)})
	definitionRaw, _ := json.Marshal(map[string]string{"native_thing_model_encoding": "raw-json-string-v1", "native_thing_model": string(depRaw)})
	base := func() *model.MarketTemplateFullData {
		return &model.MarketTemplateFullData{TemplateDefinition: definitionRaw, DeviceConfig: &model.DeviceConfigPayload{DeviceType: "1", ProtocolType: "MQTT", DeviceConnType: "B", VoucherType: "ACCESSTOKEN", AdditionalInfo: map[string]any{portableP001Key: d}}, PluginDependencies: []model.PluginDependency{p}}
	}
	if v, e := validatePortableP001Import(base()); !v || e != nil {
		t.Fatalf("valid descriptor rejected: %v", e)
	}
	noDescriptor := base()
	noDescriptor.DeviceConfig.AdditionalInfo = nil
	if v, e := validatePortableP001Import(noDescriptor); v || e != nil {
		t.Fatal("ordinary template behavior changed")
	}
	for _, mut := range []func(*model.MarketTemplateFullData){
		func(x *model.MarketTemplateFullData) { x.DeviceConfig.AdditionalInfo["tenant_id"] = "secret" },
		func(x *model.MarketTemplateFullData) { x.PluginDependencies[0].PluginName = "MQTT" },
		func(x *model.MarketTemplateFullData) { x.PluginDependencies[0].Required = false },
		func(x *model.MarketTemplateFullData) { x.PluginDependencies[0].MinVersion = "1.0.0" },
		func(x *model.MarketTemplateFullData) {
			x.DeviceConfig.ProtocolConfig = map[string]any{"endpoint": "http://192.0.2.3/"}
		},
		func(x *model.MarketTemplateFullData) {
			m := map[string]any{}
			raw, _ := json.Marshal(d)
			_ = json.Unmarshal(raw, &m)
			m["service_instance_id"] = "old-instance"
			x.DeviceConfig.AdditionalInfo[portableP001Key] = m
		},
	} {
		x := base()
		mut(x)
		if _, e := validatePortableP001Import(x); e == nil {
			t.Fatal("tampered package accepted")
		}
	}
}

func TestPortableP001VoucherRequiresBothOperatorAndInstalledCIDR(t *testing.T) {
	d := canonicalPortableP001(15)
	good := "http://172.31.219.240:8080/getOutputData"
	hostCIDR := "172.31.219.240/32"
	v, e := portableP001Voucher(d, good, hostCIDR, "172.31.219.0/24")
	if e != nil || !strings.Contains(v, good) || strings.Contains(v, "service_instance_id") {
		t.Fatalf("owner-approved endpoint refused: %v", e)
	}
	regenerated, e := sourcePortableP001(v)
	if e != nil || !reflect.DeepEqual(regenerated, d) {
		t.Fatalf("voucher not a valid portable mapping: %v", e)
	}
	for _, x := range [][3]string{
		{good, "172.31.219.0/24", "172.31.219.0/24"},
		{good, "172.31.219.241/32", "172.31.219.0/24"},
		{good, hostCIDR, "172.31.220.0/24"},
		{good, hostCIDR, "0.0.0.0/0"},
		{good, hostCIDR, "172.31.219.0/24,::/0"},
		{good, hostCIDR, ""},
		{"http://127.0.0.1/getOutputData", "127.0.0.1/32", "127.0.0.0/8"},
		{"http://169.254.169.254/getOutputData", "169.254.169.254/32", "169.254.0.0/16"},
		{"http://[fe80::1]/getOutputData", "fe80::1/128", "fe80::/64"},
		{"http://foo.invalid/getOutputData", hostCIDR, "172.31.219.0/24"},
		{good + "?token=x", hostCIDR, "172.31.219.0/24"},
		{strings.Replace(good, "getOutputData", "setPower", 1), hostCIDR, "172.31.219.0/24"},
		{strings.Replace(good, "http://", "http://user:password@", 1), hostCIDR, "172.31.219.0/24"},
	} {
		if _, e := portableP001Voucher(d, x[0], x[1], x[2]); e == nil {
			t.Fatal("unauthorized endpoint accepted")
		}
	}
}

func TestPortableP001ReservedMetadataCannotBeRepublishedWithoutOwnerLink(t *testing.T) {
	target := &model.PublishTemplateReq{DeviceConfig: &model.DeviceConfigPayload{AdditionalInfo: map[string]any{portableP001Key: canonicalPortableP001(15)}}}
	if applyPortableP001Publish(context.Background(), model.PublishToMarketReq{}, nil, target) == nil {
		t.Fatal("unverified source metadata accepted")
	}
}

func TestPortableP001InstallationRequiresExactEnabledVersion(t *testing.T) {
	old := global.DB
	defer func() { global.DB = old }()
	db, e := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if e != nil {
		t.Fatal(e)
	}
	underlying, _ := db.DB()
	defer underlying.Close()
	if e = db.AutoMigrate(&plugininstall.Installation{}); e != nil {
		t.Fatal(e)
	}
	global.DB = db
	if _, e = loadPortableP001Installation(context.Background()); e == nil {
		t.Fatal("absent plugin accepted")
	}
	row := plugininstall.Installation{ID: "fixture", TenantID: plugininstall.PlatformTenantID, PluginID: portableP001Plugin, State: plugininstall.StateEnabled, Desired: plugininstall.DesiredEnabled, CatalogVersion: "1.0.0", Health: "ok", Generation: 1, ConfigPublic: `{"HTTP_POLL_ALLOWED_CIDRS":"172.31.219.240/32"}`}
	if e = db.Create(&row).Error; e != nil {
		t.Fatal(e)
	}
	if _, e = loadPortableP001Installation(context.Background()); e == nil {
		t.Fatal("old plugin accepted")
	}
	if e = db.Model(&row).Updates(map[string]any{"catalog_version": portableP001Version, "state": plugininstall.StateUninstalled}).Error; e != nil {
		t.Fatal(e)
	}
	if _, e = loadPortableP001Installation(context.Background()); e == nil {
		t.Fatal("disabled plugin accepted")
	}
	if e = db.Model(&row).Update("state", plugininstall.StateEnabled).Error; e != nil {
		t.Fatal(e)
	}
	if _, e = loadPortableP001Installation(context.Background()); e != nil {
		t.Fatalf("ready exact P001 rejected: %v", e)
	}
}

func TestPortableP001LinkedConfigCannotPublishLegacyMQTTDependency(t *testing.T) {
	old := global.DB
	defer func() { global.DB = old }()
	db, e := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if e != nil {
		t.Fatal(e)
	}
	underlying, _ := db.DB()
	defer underlying.Close()
	global.DB = db
	for _, q := range []string{
		"CREATE TABLE devices (id TEXT, tenant_id TEXT, device_config_id TEXT, service_access_id TEXT)",
		"CREATE TABLE service_access (id TEXT, tenant_id TEXT, service_plugin_id TEXT)",
		"CREATE TABLE service_plugins (id TEXT, service_identifier TEXT, service_type INTEGER)",
		"INSERT INTO service_plugins VALUES ('p','http-poll',2),('other','different-service',2),('pm','http-poll',1)",
		"INSERT INTO service_access VALUES ('a','t','p'),('aother','t','other'),('aforeign','foreign','p'),('aproto','t','pm')",
		"INSERT INTO devices VALUES ('d','t','linked','a'),('d2','t','other','aother'),('d3','t','not-owned','aforeign'),('d4','t','proto','aproto')",
	} {
		if e = db.Exec(q).Error; e != nil {
			t.Fatal(e)
		}
	}
	mqtt, mode := "MQTT", "B"
	target := &model.PublishTemplateReq{DeviceConfig: &model.DeviceConfigPayload{}}
	for _, cfg := range []string{"linked", "other", "not-owned", "proto", "unbound"} {
		dc := &model.DeviceConfig{ID: cfg, TenantID: "t", ProtocolType: &mqtt, DeviceConnType: &mode, DeviceType: "1"}
		err := applyPortableP001Publish(context.Background(), model.PublishToMarketReq{}, dc, target)
		if (cfg == "linked") != (err != nil) {
			t.Fatalf("unexpected legacy guard result for %s: %v", cfg, err)
		}
	}
}
