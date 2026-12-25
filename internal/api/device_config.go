package api

import (
	model "project/internal/model"
	service "project/internal/service"
	utils "project/pkg/utils"

	"project/pkg/endpoint"
)

type DeviceConfigApi struct{}

// CreateDeviceConfig 创建设备配置
// @Router   /api/v1/device_config [post]
func (*DeviceConfigApi) CreateDeviceConfig(c *endpoint.Call) {
	var req model.CreateDeviceConfigReq
	if !BindAndValidate(c, &req) {
		return
	}
	var userClaims = c.MustGet("claims").(*utils.UserClaims)
	data, err := service.GroupApp.DeviceConfig.CreateDeviceConfig(&req, userClaims)
	if err != nil {
		c.Error(err)
		return
	}

	c.Set("data", data)
}

// UpdateDeviceConfig 更新设备配置
// @Router   /api/v1/device_config [put]
func (*DeviceConfigApi) UpdateDeviceConfig(c *endpoint.Call) {
	var req model.UpdateDeviceConfigReq
	if !BindAndValidate(c, &req) {
		return
	}

	var userClaims = c.MustGet("claims").(*utils.UserClaims)
	data, err := service.GroupApp.DeviceConfig.UpdateDeviceConfig(c, req, userClaims, c.GetHeader("x-token"))
	if err != nil {
		c.Error(err)
		return
	}

	c.Set("data", data)
}

// DeleteDeviceConfig 删除设备配置
// @Router   /api/v1/device_config/{id} [delete]
func (*DeviceConfigApi) DeleteDeviceConfig(c *endpoint.Call) {
	id := c.Param("id")
	var userClaims = c.MustGet("claims").(*utils.UserClaims)
	err := service.GroupApp.DeviceConfig.DeleteDeviceConfig(id, userClaims)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", nil)
}

// GetDeviceConfigById 根据ID获取设备配置
// @Router   /api/v1/device_config/{id} [get]
func (*DeviceConfigApi) HandleDeviceConfigById(c *endpoint.Call) {
	id := c.Param("id")
	var userClaims = c.MustGet("claims").(*utils.UserClaims)
	info, err := service.GroupApp.DeviceConfig.GetDeviceConfigByID(c, id, userClaims)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", info)
}

// GetDeviceConfigListByPage 设备配置分页查询
// @Router   /api/v1/device_config [get]
func (*DeviceConfigApi) HandleDeviceConfigListByPage(c *endpoint.Call) {
	var req model.GetDeviceConfigListByPageReq
	if !BindAndValidate(c, &req) {
		return
	}

	var userClaims = c.MustGet("claims").(*utils.UserClaims)

	deviceconfigList, err := service.GroupApp.DeviceConfig.GetDeviceConfigListByPage(&req, userClaims)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", deviceconfigList)
}

// @Router   /api/v1/device_config/menu [get]
func (*DeviceConfigApi) HandleDeviceConfigListMenu(c *endpoint.Call) {
	var req model.GetDeviceConfigListMenuReq
	if !BindAndValidate(c, &req) {
		return
	}

	var userClaims = c.MustGet("claims").(*utils.UserClaims)

	deviceconfigList, err := service.GroupApp.DeviceConfig.GetDeviceConfigListMenu(&req, userClaims)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", deviceconfigList)
}

// BatchUpdateDeviceConfig 批量绑定设备到网关（支持多级网关）
// @Router   /api/v1/device_config/batch [put]
func (*DeviceConfigApi) BatchUpdateDeviceConfig(c *endpoint.Call) {
	var req model.BatchUpdateDeviceConfigReq
	if !BindAndValidate(c, &req) {
		return
	}

	err := service.GroupApp.DeviceConfig.BatchUpdateDeviceConfig(&req, c.MustGet("claims").(*utils.UserClaims))
	if err != nil {
		c.Error(err)
		return
	}

	c.Set("data", nil)
}

// /api/v1/device_config/connect
func (*DeviceConfigApi) HandleDeviceConfigConnect(c *endpoint.Call) {
	var param model.DeviceIDReq
	if !BindAndValidate(c, &param) {
		return
	}
	lang := c.GetHeader("Accept-Language")
	data, err := service.GroupApp.DeviceConfig.GetDeviceConfigConnect(c, param.DeviceID, lang)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", data)
}

// /api/v1/device_config/voucher_type
func (*DeviceConfigApi) HandleVoucherType(c *endpoint.Call) {
	var param model.GetVoucherTypeReq
	if !BindAndValidate(c, &param) {
		return
	}
	lang := c.GetHeader("Accept-Language")
	data, err := service.GroupApp.DeviceConfig.GetVoucherTypeForm(param.DeviceType, param.ProtocolType, lang)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", data)
}

// 根据设备配置id获取自动化动作中下拉列表
// /api/v1/device_config/metrics/menu [get]
func (*DeviceConfigApi) HandleActionByDeviceConfigID(c *endpoint.Call) {
	var param model.GetActionByDeviceConfigIDReq
	if !BindAndValidate(c, &param) {
		return
	}
	list, err := service.GroupApp.DeviceConfig.GetActionByDeviceConfigID(c.Request.Context(), param.DeviceConfigID, c.MustGet("claims").(*utils.UserClaims), communitySessionAuthorization(c))
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", list)
}

// 根据设备配置id获取自动化动作中下拉列表
// /api/v1/device_config/metrics/condition/menu
func (*DeviceConfigApi) HandleConditionByDeviceConfigID(c *endpoint.Call) {
	var param model.GetActionByDeviceConfigIDReq
	if !BindAndValidate(c, &param) {
		return
	}
	list, err := service.GroupApp.DeviceConfig.GetConditionByDeviceConfigID(c.Request.Context(), param.DeviceConfigID, c.MustGet("claims").(*utils.UserClaims), communitySessionAuthorization(c))
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", list)
}
