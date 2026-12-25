package api

import (
	model "project/internal/model"
	service "project/internal/service"
	"project/pkg/errcode"
	utils "project/pkg/utils"

	"project/pkg/endpoint"
)

type BoardApi struct{}

// CreateBoard 创建看板
// @Router   /api/v1/board [post]
func (*BoardApi) CreateBoard(c *endpoint.Call) {
	var req model.CreateBoardReq
	if !BindAndValidate(c, &req) {
		return
	}

	userClaims := c.MustGet("claims").(*utils.UserClaims)
	req.TenantID = userClaims.TenantID

	boardInfo, err := service.GroupApp.Board.CreateBoard(c, &req)
	if err != nil {
		c.Error(err)
		return
	}

	c.Set("data", boardInfo)
}

// UpdateBoard 更新看板
// @Router   /api/v1/board [put]
func (*BoardApi) UpdateBoard(c *endpoint.Call) {
	var req model.UpdateBoardReq
	if !BindAndValidate(c, &req) {
		return
	}

	// if req.Description == nil && req.Name == "" && req.HomeFlag == "" {
	// 	c.JSON(http.StatusOK, map[string]any{"code": 400, "message": "修改内容不能为空"})
	// 	return
	// }

	userClaims := c.MustGet("claims").(*utils.UserClaims)
	req.TenantID = userClaims.TenantID

	d, err := service.GroupApp.Board.UpdateBoard(c, &req)
	if err != nil {
		c.Error(err)
		return
	}

	c.Set("data", d)
}

// DeleteBoard 删除看板
// @Router   /api/v1/board/{id} [delete]
func (*BoardApi) DeleteBoard(c *endpoint.Call) {
	id := c.Param("id")
	err := service.GroupApp.Board.DeleteBoard(id)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", nil)
}

// GetBoardListByPage 看板分页查询
// @Router   /api/v1/board [get]
func (*BoardApi) HandleBoardListByPage(c *endpoint.Call) {
	var req model.GetBoardListByPageReq
	if !BindAndValidate(c, &req) {
		return
	}
	userClaims := c.MustGet("claims").(*utils.UserClaims)
	boardList, err := service.GroupApp.Board.GetBoardListByPage(&req, userClaims)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", boardList)
}

// GetBoard 看板详情查询
// @Router   /api/v1/board/{id} [get]
func (*BoardApi) HandleBoard(c *endpoint.Call) {
	id := c.Param("id")
	userClaims := c.MustGet("claims").(*utils.UserClaims)
	board, err := service.GroupApp.Board.GetBoard(id, userClaims)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", board)
}

// GetBoardListByTenantId 首页看板查询
// @Router   /api/v1/board/home [get]
func (*BoardApi) HandleBoardListByTenantId(c *endpoint.Call) {
	userClaims := c.MustGet("claims").(*utils.UserClaims)

	boardList, err := service.GroupApp.Board.GetBoardListByTenantId(userClaims.TenantID)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", boardList)
}

// GetDeviceTotal 设备总数
// @Router   /api/v1/board/device/total [get]
func (*BoardApi) HandleDeviceTotal(c *endpoint.Call) {
	userClaims := c.MustGet("claims").(*utils.UserClaims)

	board := service.GroupApp.Board
	total, err := board.GetDeviceTotal(c, userClaims.Authority, userClaims.TenantID)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", total)
}

// GetDevice 设备信息
// @Router   /api/v1/board/device [get]
func (*BoardApi) HandleDevice(c *endpoint.Call) {
	userClaims := c.MustGet("claims").(*utils.UserClaims)

	board := service.GroupApp.Board
	data, err := board.GetDevice(c, userClaims)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", data)
}

// GetTenant 租户信息
// @Router   /api/v1/board/tenant [get]
func (*BoardApi) HandleTenant(c *endpoint.Call) {
	// TODO::不知道需不需要再次验证用户信息
	users := service.UsersService{}
	data, err := users.GetTenant(c)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", data)
}

// GetTenantUserInfo 租户下用户信息
// @Router   /api/v1/board/tenant/user/info [get]
func (*BoardApi) HandleTenantUserInfo(c *endpoint.Call) {
	userClaims := c.MustGet("claims").(*utils.UserClaims)
	tenantID := userClaims.TenantID
	// 根据租户ID查询租户信息
	tenantInfo, err := service.GroupApp.User.GetTenantInfo(tenantID)
	if err != nil {
		c.Error(err)
		return
	}
	users := service.UsersService{}
	data, err := users.GetTenantUserInfo(c, tenantInfo.Email)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", data)
}

// GetTenantDeviceInfo 租户下设备信息
// @Router   /api/v1/board/tenant/device/info [get]
func (*BoardApi) HandleTenantDeviceInfo(c *endpoint.Call) {
	userClaims := c.MustGet("claims").(*utils.UserClaims)

	board := service.GroupApp.Board
	total, err := board.GetDeviceByTenantID(c, userClaims.TenantID)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", total)
}

// GetUserInfo 个人信息查询
// @Router   /api/v1/board/user/info [get]
func (*BoardApi) HandleUserInfo(c *endpoint.Call) {
	userClaims := c.MustGet("claims").(*utils.UserClaims)

	// 根据租户ID查询租户信息
	users := service.UsersService{}
	data, err := users.GetTenantInfo(c, userClaims.Email)
	if err != nil {
		c.Error(err)
		return
	}
	// 清除敏感信息
	if dataMap, ok := data.(map[string]interface{}); ok {
		delete(dataMap, "password")
	}
	c.Set("data", data)
}

// UpdateUserInfo 更新个人信息
// @Router   /api/v1/board/user/update [post]
func (*BoardApi) UpdateUserInfo(c *endpoint.Call) {
	var param model.UsersUpdateReq
	if !BindAndValidate(c, &param) {
		return
	}

	userClaims := c.MustGet("claims").(*utils.UserClaims)

	users := service.UsersService{}
	err := users.UpdateTenantInfo(c, userClaims, &param)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", nil)
}

// UpdateUserInfoPassword 更新个人密码
// @Router   /api/v1/board/user/update/password [post]
func (*BoardApi) UpdateUserInfoPassword(c *endpoint.Call) {
	var param model.UsersUpdatePasswordReq
	if !BindAndValidate(c, &param) {
		return
	}

	userClaims := c.MustGet("claims").(*utils.UserClaims)

	users := service.UsersService{}
	err := users.UpdateTenantInfoPassword(c, userClaims, &param)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", nil)
}

// GetDeviceTrend 获取设备在线趋势
// @Router   /api/v1/board/trend [get]
func (*BoardApi) GetDeviceTrend(c *endpoint.Call) {
	var deviceTrendReq model.DeviceTrendReq
	if !BindAndValidate(c, &deviceTrendReq) {
		return
	}

	// 获取用户claims
	userClaims := c.MustGet("claims").(*utils.UserClaims)

	// 如果请求中没有指定tenantID,则使用当前用户的tenantID
	if deviceTrendReq.TenantID == nil || *deviceTrendReq.TenantID == "" {
		deviceTrendReq.TenantID = &userClaims.TenantID
	}

	// 权限检查 - 只有系统管理员可以查看其他租户的数据
	if *deviceTrendReq.TenantID != userClaims.TenantID && userClaims.Authority != "SYS_ADMIN" {
		c.Error(errcode.New(errcode.CodeNoPermission))
		return
	}

	// 校验时间范围
	if deviceTrendReq.StartTime != nil && deviceTrendReq.EndTime != nil {
		if *deviceTrendReq.StartTime > *deviceTrendReq.EndTime {
			c.Error(errcode.WithVars(errcode.CodeParamError, map[string]interface{}{
				"message": "start_time must be less than or equal to end_time",
			}))
			return
		}
		const maxRangeSeconds = int64(30 * 24 * 3600) // 30天
		if *deviceTrendReq.EndTime-*deviceTrendReq.StartTime > maxRangeSeconds {
			c.Error(errcode.WithVars(errcode.CodeParamError, map[string]interface{}{
				"message": "time range must not exceed 30 days",
			}))
			return
		}
	}

	// 调用service层获取趋势数据
	trend, err := service.GroupApp.Device.GetDeviceTrend(c, *deviceTrendReq.TenantID, deviceTrendReq.StartTime, deviceTrendReq.EndTime)
	if err != nil {
		c.Error(err)
		return
	}

	c.Set("data", trend)
}
