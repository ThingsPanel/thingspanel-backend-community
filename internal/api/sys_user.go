package api

import (
	model "project/internal/model"
	service "project/internal/service"
	"project/pkg/endpoint"
	utils "project/pkg/utils"
)

type UserApi struct{}

// CreateUser 创建用户
// @Router   /api/v1/user [post]
func (*UserApi) CreateUser(c *endpoint.Call) {
	var createUserReq model.CreateUserReq

	if !BindAndValidate(c, &createUserReq) {
		return
	}

	userClaims := c.MustGet("claims").(*utils.UserClaims)

	err := service.GroupApp.User.CreateUser(&createUserReq, userClaims)
	if err != nil {
		c.Error(err)
		return
	}

	c.Set("data", nil)
}

// GetUserListByPage 分页获取用户列表
// @Router   /api/v1/user [get]
func (*UserApi) HandleUserListByPage(c *endpoint.Call) {
	var userListReq model.UserListReq

	if !BindAndValidate(c, &userListReq) {
		return
	}

	userClaims := c.MustGet("claims").(*utils.UserClaims)

	userList, err := service.GroupApp.User.GetUserListByPage(&userListReq, userClaims)
	if err != nil {
		c.Error(err)
		return
	}

	c.Set("data", userList)
}

// HandleTenantStatistics 获取租户数据概览
// @Router /api/v1/user/tenant/statistics [get]
func (*UserApi) HandleTenantStatistics(c *endpoint.Call) {
	userClaims := c.MustGet("claims").(*utils.UserClaims)

	statistics, err := service.GroupApp.User.GetTenantStatistics(c.Request.Context(), userClaims)
	if err != nil {
		c.Error(err)
		return
	}

	c.Set("data", statistics)
}

// UpdateUser 修改用户信息
// @Router   /api/v1/user [put]
func (*UserApi) UpdateUser(c *endpoint.Call) {
	var updateUserReq model.UpdateUserReq

	if !BindAndValidate(c, &updateUserReq) {
		return
	}

	userClaims := c.MustGet("claims").(*utils.UserClaims)

	err := service.GroupApp.User.UpdateUser(&updateUserReq, userClaims)
	if err != nil {
		c.Error(err)
		return
	}

	c.Set("data", nil)
}

// DeleteUser 删除用户
// @Router   /api/v1/user/{id} [delete]
func (*UserApi) DeleteUser(c *endpoint.Call) {
	id := c.Param("id")

	userClaims := c.MustGet("claims").(*utils.UserClaims)

	err := service.GroupApp.User.DeleteUser(id, userClaims)
	if err != nil {
		c.Error(err)
		return
	}

	c.Set("data", nil)
}

// GetUser 获取用户信息
// @Router   /api/v1/user/{id} [get]
func (*UserApi) HandleUser(c *endpoint.Call) {
	id := c.Param("id")

	userClaims := c.MustGet("claims").(*utils.UserClaims)

	user, err := service.GroupApp.User.GetUser(id, userClaims)
	if err != nil {
		c.Error(err)
		return
	}

	// 清除敏感信息
	if userMap, ok := user.(map[string]interface{}); ok {
		delete(userMap, "password")
	}

	c.Set("data", user)
}

// 获取租户ID
// @Router   /api/v1/user/tenant/id [get]
func (*UserApi) GetTenantID(c *endpoint.Call) {
	userClaims := c.MustGet("claims").(*utils.UserClaims)
	tenantID := userClaims.TenantID

	c.Set("data", tenantID)
}

// UpdateUserAddress 更新用户地址信息
// @Summary      更新用户地址信息
// @Description  更新指定用户的地址信息，支持创建新地址或更新现有地址
// @Tags         用户管理
// @Accept       json
// @Produce      json
// @Param        id path string true "用户ID"
// @Param        request body model.UpdateUserAddressReq true "地址信息"
// @Success      200 {object} interface{} "成功"
// @Failure      400 {object} errcode.Error "错误响应"
// @Router       /api/v1/user/address/{id} [put]
func (*UserApi) UpdateUserAddress(c *endpoint.Call) {
	id := c.Param("id")
	var updateAddressReq model.UpdateUserAddressReq

	if !BindAndValidate(c, &updateAddressReq) {
		return
	}

	userClaims := c.MustGet("claims").(*utils.UserClaims)

	err := service.GroupApp.User.UpdateUserAddress(id, &updateAddressReq, userClaims)
	if err != nil {
		c.Error(err)
		return
	}

	c.Set("data", nil)
}

// GetUserSelector 用户选择器接口
// @Summary      用户选择器
// @Description  获取租户管理员和租户用户的选择器列表，支持名称模糊匹配
// @Tags         用户管理
// @Accept       json
// @Produce      json
// @Param        name query string false "用户名称（模糊匹配）"
// @Param        page query int false "页码，默认1"
// @Param        page_size query int false "每页数量，默认20"
// @Success      200 {object} interface{} "成功"
// @Failure      400 {object} errcode.Error "错误响应"
// @Router       /api/v1/user/selector [get]
func (*UserApi) GetUserSelector(c *endpoint.Call) {
	var req model.UserSelectorReq
	if !BindAndValidate(c, &req) {
		return
	}

	userClaims := c.MustGet("claims").(*utils.UserClaims)

	result, err := service.GroupApp.User.GetUserSelector(&req, userClaims)
	if err != nil {
		c.Error(err)
		return
	}

	c.Set("data", result)
}
