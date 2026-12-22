package api

import (
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"net/http/httptest"
	"project/internal/middleware"
	"project/internal/model"
	"project/internal/plugininstall"
	"project/pkg/global"
	"testing"
)

func TestManagedModbusDirectListUsesLiveInstallationAndProjectedEnabledDevices(t *testing.T) {
	db, e := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	if e != nil {
		t.Fatal(e)
	}
	if e = db.AutoMigrate(&model.Device{}, &model.DeviceConfig{}, &plugininstall.Installation{}); e != nil {
		t.Fatal(e)
	}
	if e = db.Exec("CREATE TABLE device_topic_mappings (device_config_id text, enabled boolean)").Error; e != nil {
		t.Fatal(e)
	}
	previous := global.DB
	global.DB = db
	t.Cleanup(func() { global.DB = previous; p, _ := db.DB(); p.Close() })
	install := plugininstall.Installation{ID: "install", PluginID: plugininstall.ModbusPluginID, Generation: 2, Desired: plugininstall.DesiredEnabled, State: plugininstall.StateEnabled}
	if e = db.Create(&install).Error; e != nil {
		t.Fatal(e)
	}
	t.Setenv("TP_MODBUS_DIRECT_ALLOWED_TENANTS", "d0183ac6-a386-5a98-9433-a9b90447076a")
	t.Setenv("TP_MODBUS_DIRECT_ALLOWED_TARGETS", "192.0.2.10:502")
	protocol := "MODBUS_TCP"
	marker := `{"native_modbus_projection":true}`
	commands := `{"CommandRawList":[{"FunctionCode":3}]}`
	params := `{"host":"192.0.2.10","port":502,"unitId":1}`
	for _, id := range []string{"enabled", "disabled", "unprojected"} {
		cfg := model.DeviceConfig{ID: id, Name: id, TenantID: "tenant", DeviceType: "1", ProtocolType: &protocol, ProtocolConfig: &commands}
		if id != "unprojected" {
			cfg.AdditionalInfo = &marker
		}
		if e = db.Create(&cfg).Error; e != nil {
			t.Fatal(e)
		}
		state := "enabled"
		if id == "disabled" {
			state = "disabled"
		}
		device := model.Device{ID: id, DeviceNumber: id, TenantID: "tenant", DeviceConfigID: &cfg.ID, ProtocolConfig: &params, IsEnabled: state, ActivateFlag: "active"}
		if e = db.Create(&device).Error; e != nil {
			t.Fatal(e)
		}
	}
	request := func(generation int64) *gin.Context {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/api/v1/plugin/modbus/direct-devices", nil)
		c.Set(middleware.PluginRuntimeIdentityKey, &middleware.PluginRuntimeIdentity{PluginInstance: plugininstall.ModbusPluginID, ServiceIdentifier: plugininstall.ModbusServiceIdentifier, Generation: generation})
		return c
	}
	c := request(2)
	(&ProtocolPluginApi{}).ManagedModbusDirectDevices(c)
	value, ok := c.Get("data")
	if !ok {
		t.Fatal("no data")
	}
	list := value.(map[string]interface{})["list"].([]map[string]interface{})
	if len(list) != 1 || list[0]["id"] != "enabled" {
		t.Fatalf("unexpected direct scope: %+v", list)
	}
	c = request(1)
	(&ProtocolPluginApi{}).ManagedModbusDirectDevices(c)
	if _, ok := c.Get("data"); ok {
		t.Fatal("stale installation received direct devices")
	}
}
