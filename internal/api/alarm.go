package api

import (
	"fmt"

	"project/internal/model"
	"project/internal/service"
	"project/pkg/errcode"
	"project/pkg/utils"

	"project/pkg/endpoint"
)

type AlarmApi struct{}

// /api/v1/alarm/config [post]
func (*AlarmApi) CreateAlarmConfig(c *endpoint.Call) {
	var req model.CreateAlarmConfigReq
	if !BindAndValidate(c, &req) {
		return
	}
	userClaims := c.MustGet("claims").(*utils.UserClaims)
	req.TenantID = userClaims.TenantID
	data, err := service.GroupApp.Alarm.CreateAlarmConfig(&req)
	if err != nil {
		c.Error(err)
		return
	}

	c.Set("data", data)
}

// /api/v1/alarm/config/{id} [Delete]
func (*AlarmApi) DeleteAlarmConfig(c *endpoint.Call) {
	id := c.Param("id")
	if id == "" {
		c.Error(errcode.WithData(errcode.CodeParamError, map[string]interface{}{
			"err": fmt.Sprintf("id is %s", id),
		}))
		return
	}

	err := service.GroupApp.Alarm.DeleteAlarmConfig(id)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", nil)
}

// /api/v1/alarm/config [PUT]
func (*AlarmApi) UpdateAlarmConfig(c *endpoint.Call) {
	var req model.UpdateAlarmConfigReq
	if !BindAndValidate(c, &req) {
		return
	}
	userClaims := c.MustGet("claims").(*utils.UserClaims)
	req.TenantID = &userClaims.TenantID
	data, err := service.GroupApp.Alarm.UpdateAlarmConfig(&req)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", data)
}

// /api/v1/alarm/config [GET]
func (*AlarmApi) ServeAlarmConfigListByPage(c *endpoint.Call) {
	var req model.GetAlarmConfigListByPageReq
	if !BindAndValidate(c, &req) {
		return
	}
	userClaims := c.MustGet("claims").(*utils.UserClaims)
	req.TenantID = userClaims.TenantID

	data, err := service.GroupApp.Alarm.GetAlarmConfigListByPage(&req)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", data)
}

// /api/v1/alarm/info [put]
func (*AlarmApi) UpdateAlarmInfo(c *endpoint.Call) {
	var req model.UpdateAlarmInfoReq
	if !BindAndValidate(c, &req) {
		return
	}
	userClaims := c.MustGet("claims").(*utils.UserClaims)

	data, err := service.GroupApp.Alarm.UpdateAlarmInfo(&req, userClaims.ID)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", data)
}

// /api/v1/alarm/info/batch [put]
func (*AlarmApi) BatchUpdateAlarmInfo(c *endpoint.Call) {
	var req model.UpdateAlarmInfoBatchReq
	if !BindAndValidate(c, &req) {
		return
	}
	userClaims := c.MustGet("claims").(*utils.UserClaims)

	err := service.GroupApp.Alarm.UpdateAlarmInfoBatch(&req, userClaims.ID)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", nil)
}

// /api/v1/alarm/info [get]
func (*AlarmApi) HandleAlarmInfoListByPage(c *endpoint.Call) {
	var req model.GetAlarmInfoListByPageReq
	if !BindAndValidate(c, &req) {
		return
	}
	userClaims := c.MustGet("claims").(*utils.UserClaims)
	req.TenantID = userClaims.TenantID

	data, err := service.GroupApp.Alarm.GetAlarmInfoListByPage(&req)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", data)
}

// /api/v1/alarm/info/history [get]
func (*AlarmApi) HandleAlarmHisttoryListByPage(c *endpoint.Call) {
	//
	var req model.GetAlarmHisttoryListByPage
	if !BindAndValidate(c, &req) {
		return
	}
	userClaims := c.MustGet("claims").(*utils.UserClaims)

	data, err := service.GroupApp.Alarm.GetAlarmHisttoryListByPage(&req, userClaims.TenantID)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", data)
}

// /api/v1/alarm/info/history [put]
func (*AlarmApi) AlarmHistoryDescUpdate(c *endpoint.Call) {
	//
	var req model.AlarmHistoryDescUpdateReq
	if !BindAndValidate(c, &req) {
		return
	}
	userClaims := c.MustGet("claims").(*utils.UserClaims)

	err := service.GroupApp.Alarm.AlarmHistoryDescUpdate(&req, userClaims.TenantID)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", nil)
}

func (*AlarmApi) HandleDeviceAlarmStatus(c *endpoint.Call) {
	//
	var req model.GetDeviceAlarmStatusReq
	if !BindAndValidate(c, &req) {
		return
	}
	// var userClaims = c.MustGet("claims").(*utils.UserClaims)

	ok := service.GroupApp.Alarm.GetDeviceAlarmStatus(&req)
	c.Set("data", map[string]bool{
		"alarm": ok,
	})
}

// /api/v1/alarm/info/config/device [get]
func (*AlarmApi) HandleConfigByDevice(c *endpoint.Call) {
	//
	var req model.GetDeviceAlarmStatusReq
	if !BindAndValidate(c, &req) {
		return
	}
	// var userClaims = c.MustGet("claims").(*utils.UserClaims)

	list, err := service.GroupApp.Alarm.GetConfigByDevice(&req)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", list)
}

// /api/v1/alarm/info/history/{id} [GET]
func (*AlarmApi) HandleAlarmInfoHistory(c *endpoint.Call) {
	id := c.Param("id")
	if id == "" {
		c.Error(errcode.WithData(errcode.CodeParamError, map[string]interface{}{
			"err": fmt.Sprintf("id is %s", id),
		}))
		return
	}

	tenantID := c.MustGet("claims").(*utils.UserClaims).TenantID
	var data map[string]interface{}
	var err error
	switch c.Query("recordType") {
	case "", "history":
		data, err = service.GroupApp.Alarm.GetAlarmInfoHistoryByID(id, tenantID)
	case "info":
		data, err = service.GroupApp.Alarm.GetAlarmNotificationInfoByID(id, tenantID)
	default:
		c.Error(errcode.New(errcode.CodeParamError))
		return
	}
	if err != nil {
		c.Error(err)
		return
	}

	c.Set("data", data)
}

// GetAlarmDeviceCountsByTenant 获取租户下告警状态的设备数量
// @Summary 获取租户下告警状态的设备数量
// @Description 获取租户下不同告警状态的设备数量统计
// @Tags 告警管理
// @Accept json
// @Produce json
// @Success 200 {object} model.AlarmDeviceCountsResponse
// @Router /api/v1/alarm/device/counts [get]
func (api *AlarmApi) GetAlarmDeviceCountsByTenant(c *endpoint.Call) {
	// 获取用户信息
	userClaims := c.MustGet("claims").(*utils.UserClaims)

	// 调用服务层获取告警设备数量
	counts, err := service.GroupApp.Alarm.GetAlarmDeviceCountsByTenant(userClaims.TenantID)
	if err != nil {
		c.Error(err)
		return
	}

	c.Set("data", counts)
}

// /api/v1/alarm/info/history/{id} [DELETE]
func (*AlarmApi) DeleteAlarmHistory(c *endpoint.Call) {
	id := c.Param("id")
	if id == "" {
		c.Error(errcode.WithData(errcode.CodeParamError, map[string]interface{}{
			"err": fmt.Sprintf("id is %s", id),
		}))
		return
	}

	userClaims := c.MustGet("claims").(*utils.UserClaims)

	err := service.GroupApp.Alarm.DeleteAlarmHistory(id, userClaims.TenantID)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", nil)
}
