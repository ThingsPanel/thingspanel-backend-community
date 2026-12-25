package api

import (
	model "project/internal/model"
	service "project/internal/service"
	"project/pkg/errcode"
	utils "project/pkg/utils"

	"project/pkg/endpoint"
)

type UserApi struct{}

// Login
// @Summary      用户登录
// @Description  认证令牌(Token)将在用户成功登录后生成并返回。客户端需要在后续所有需要认证的API请求中，将此令牌添加到HTTP请求头(Header)的'x-token'字段中。服务器将通过验证此令牌来确认用户身份并授权访问受保护资源。
// @Tags         用户认证
// @Accept       json
// @Produce      json
// @Param        request body model.LoginReq true "登录凭证" example({"email":"user@example.com","password":"yourpassword"})
// @Success      200 {object} model.LoginRsp "成功"
// @Failure      400 {object} errcode.Error "错误响应"
// @Router       /api/v1/login [post]
// @example request - "请求示例" {"email":"test@test.cn","password":"123456"}
func (*UserApi) Login(c *endpoint.Call) {
	var loginReq model.LoginReq
	if !BindAndValidate(c, &loginReq) {
		return
	}

	result := utils.ValidateInput(loginReq.Email)
	if !result.IsValid {
		c.Error(errcode.WithData(200013, map[string]interface{}{
			"error": result.Message,
		}))
		return
	}

	if result.Type == utils.Phone {
		// 通过手机号获取用户邮箱
		email, err := service.GroupApp.User.GetUserEmailByPhoneNumber(loginReq.Email)
		if err != nil {
			c.Error(err)
			return
		}
		loginReq.Email = email
	}

	loginLock := service.NewLoginLock()

	// 检查是否需要锁定账户
	if loginLock.MaxFailedAttempts > 0 {
		if err := loginLock.GetAllowLogin(c, loginReq.Email); err != nil {
			c.Error(err)
			return
		}
	}

	loginRsp, err := service.GroupApp.User.Login(c, &loginReq)
	if err != nil {
		_ = loginLock.LoginFail(c, loginReq.Email)
		c.Error(err)
		return
	}
	_ = loginLock.LoginSuccess(c, loginReq.Email)
	c.Set("data", loginRsp)
}

// GET /api/v1/user/logout
func (*UserApi) Logout(c *endpoint.Call) {
	token := c.GetHeader("x-token")
	err := service.GroupApp.User.Logout(token)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", nil)
}

// GET /api/v1/user/refresh
func (*UserApi) RefreshToken(c *endpoint.Call) {
	userClaims := c.MustGet("claims").(*utils.UserClaims)
	loginRsp, err := service.GroupApp.User.RefreshToken(userClaims)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", loginRsp)
}

// GET /api/v1/verification/code
func (*UserApi) HandleVerificationCode(c *endpoint.Call) {
	email := c.Query("email")
	isRegister := c.Query("is_register")
	err := service.GroupApp.User.GetVerificationCode(email, isRegister)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", nil)
}

// POST /api/v1/reset/password
func (*UserApi) ResetPassword(c *endpoint.Call) {
	var resetPasswordReq model.ResetPasswordReq
	if !BindAndValidate(c, &resetPasswordReq) {
		return
	}

	err := service.GroupApp.User.ResetPassword(c, &resetPasswordReq)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", nil)
}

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

// GetUserDetail 个人信息查看接口
// @Router   /api/v1/user/detail [get]
func (*UserApi) HandleUserDetail(c *endpoint.Call) {
	userClaims := c.MustGet("claims").(*utils.UserClaims)

	user, err := service.GroupApp.User.GetUserDetail(userClaims)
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

// UpdateUsers 修改用户信息
// @Router   /api/v1/user/update [put]
func (*UserApi) UpdateUsers(c *endpoint.Call) {
	var updateUserInfoReq model.UpdateUserInfoReq

	if !BindAndValidate(c, &updateUserInfoReq) {
		return
	}

	userClaims := c.MustGet("claims").(*utils.UserClaims)

	err := service.GroupApp.User.UpdateUserInfo(c, &updateUserInfoReq, userClaims)
	if err != nil {
		c.Error(err)
	}

	c.Set("data", nil)
}

// /api/v1/user/transform
func (*UserApi) TransformUser(c *endpoint.Call) {
	var transformUserReq model.TransformUserReq

	if !BindAndValidate(c, &transformUserReq) {
		return
	}

	userClaims := c.MustGet("claims").(*utils.UserClaims)

	loginRsp, err := service.GroupApp.User.TransformUser(&transformUserReq, userClaims)
	if err != nil {
		c.Error(err)
		return
	}

	c.Set("data", loginRsp)
}

// EmailRegister /api/v1/tenant/email/register POST
// @description 租户邮箱注册
func (*UserApi) EmailRegister(c *endpoint.Call) {
	var req model.EmailRegisterReq
	if !BindAndValidate(c, &req) {
		return
	}
	loginRsp, err := service.GroupApp.EmailRegister(c, &req)
	if err != nil {
		c.Error(err)
		return
	}

	c.Set("data", loginRsp)
}

// HasAdmin GET /api/v1/tenant/has-admin
// @description 检查是否存在超管账号
func (*UserApi) HasAdmin(c *endpoint.Call) {
	exists, err := service.GroupApp.User.CheckSysAdminExists()
	if err != nil {
		c.Error(err)
		return
	}

	c.Set("data", map[string]any{"has_admin": exists})
}

// SetupState GET /api/v1/tenant/setup-state
// @description 获取首次安装状态，供登录页决定展示登录还是注册
func (*UserApi) SetupState(c *endpoint.Call) {
	state, err := service.GroupApp.User.GetTenantSetupState()
	if err != nil {
		c.Error(err)
		return
	}

	c.Set("data", state)
}

// InitSuperAdmin POST /api/v1/tenant/super-admin/init
// @description 首次安装本地超管初始化
func (*UserApi) InitSuperAdmin(c *endpoint.Call) {
	var req model.SuperAdminInitReq
	if !BindAndValidate(c, &req) {
		return
	}

	loginRsp, err := service.GroupApp.User.InitSuperAdmin(c, &req)
	if err != nil {
		c.Error(err)
		return
	}

	c.Set("data", loginRsp)
}

// MarketRegister POST /api/v1/tenant/market-register
// @description 兼容旧接口：本地超管初始化
func (*UserApi) MarketRegister(c *endpoint.Call) {
	var req model.SuperAdminInitReq
	if !BindAndValidate(c, &req) {
		return
	}

	loginRsp, err := service.GroupApp.User.InitSuperAdmin(c, &req)
	if err != nil {
		c.Error(err)
		return
	}

	c.Set("data", loginRsp)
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
