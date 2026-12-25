package api

import (
	"project/initialize"
	"project/internal/middleware"
	model "project/internal/model"
	service "project/internal/service"
	"project/pkg/errcode"
	"project/pkg/global"

	"project/pkg/endpoint"
)

type ProtocolPluginApi struct{}

// GetProtocolPluginForm 根据协议类型获取设备配置表单
// @Router   /api/v1/protocol_plugin/config_form [get]
func (*ProtocolPluginApi) HandleProtocolPluginFormByProtocolType(c *endpoint.Call) {
	var req model.GetProtocolPluginFormByProtocolType
	if !BindAndValidate(c, &req) {
		return
	}

	data, err := service.GroupApp.ServicePlugin.GetProtocolPluginFormByProtocolType(req.ProtocolType, req.DeviceType)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", data)
}

// /api/v1/plugin/device/config
// 协议插件获取设备配置
func (*ProtocolPluginApi) HandleDeviceConfigForProtocolPlugin(c *endpoint.Call) {
	var req model.GetDeviceConfigReq
	if !BindAndValidate(c, &req) {
		return
	}
	if id := modbusRuntimeIdentity(c); id != nil {
		if !sharedModbusInstallationLive(global.DB, id) {
			scopeDenied(c)
			return
		}
		db := global.DB.WithContext(c.Request.Context())
		gateway, err := managedModbusGateway(db, req)
		if err != nil {
			scopeDenied(c)
			return
		}
		data, err := service.GroupApp.ProtocolPlugin.BuildDeviceConfig(gateway, func() ([]*model.Device, error) {
			return managedModbusChildren(db, gateway)
		})
		if err != nil {
			c.Error(err)
			return
		}
		c.Set("data", data)
		return
	}
	if !pluginMayReadDevice(c, req) {
		return
	}

	// 限流检查：只对voucher和device_number进行限流
	var limitKey string
	if req.Voucher != "" {
		limitKey = "device_auth_voucher:" + req.Voucher
	} else if req.DeviceNumber != "" {
		limitKey = "device_auth_device_number:" + req.DeviceNumber
	}

	// This is an authenticated service lookup after pluginMayReadDevice has
	// checked the live installation and device scope. Device-ID lookup is already
	// unlimited; applying the anonymous number-auth limiter here breaks a device's
	// simultaneous uplink, command and poll requests. Legacy callers stay limited.
	value, _ := c.Get(middleware.PluginRuntimeIdentityKey)
	identity, managed := value.(*middleware.PluginRuntimeIdentity)
	sharedHTTP := managed && identity != nil && identity.TenantID == "" && identity.ServiceIdentifier == "HTTP" && !legacyPluginRequest(c)
	if limitKey != "" && !sharedHTTP {
		limiter := initialize.NewDeviceAuthLimiter()
		if !limiter.Allow(limitKey) {
			c.Error(errcode.WithData(errcode.CodeRateLimit, map[string]interface{}{
				"error": "Request rate limit exceeded, please try again later",
			}))
			return
		}
	}

	data, err := service.GroupApp.ProtocolPlugin.GetDeviceConfig(req)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", data)
}

// 通过协议标识符获取设备配置（包含设备信息）
// /api/v1/plugin/devices
func (*ProtocolPluginApi) HandleDeviceConfigForProtocolPluginByProtocolType(c *endpoint.Call) {
	var req model.GetDevicesByProtocolPluginReq
	if !BindAndValidate(c, &req) {
		return
	}

	identity, ok := requirePluginService(c, req.ServiceIdentifier)
	if !ok {
		return
	}
	if identity != nil {
		req.TenantID = identity.TenantID
	}
	if identity != nil && identity.TenantID == "" && identity.ServiceIdentifier == "HTTP" {
		if req.DeviceType != "1" {
			scopeDenied(c)
			return
		}
		data, err := sharedHTTPDeviceList(req)
		if err != nil {
			c.Error(err)
			return
		}
		c.Set("data", data)
		return
	}
	data, err := service.GroupApp.ProtocolPlugin.GetDevicesByProtocolPlugin(req)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", data)
}
