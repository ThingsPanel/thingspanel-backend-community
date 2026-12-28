package api

import (
	"project/internal/diagnostics"
	model "project/internal/model"
	service "project/internal/service"
	"project/pkg/errcode"
	utils "project/pkg/utils"
	"strings"

	"github.com/sirupsen/logrus"

	"project/pkg/endpoint"
)

type DeviceApi struct{}

// CreateDevice 创建设备
// @Router   /api/v1/device [post]
func (*DeviceApi) CreateDevice(c *endpoint.Call) {
	var req model.CreateDeviceReq
	if !BindAndValidate(c, &req) {
		return
	}
	userClaims := c.MustGet("claims").(*utils.UserClaims)
	data, err := service.GroupApp.Device.CreateDevice(req, userClaims)
	if err != nil {
		c.Error(err)
		return
	}

	c.Set("data", data)
}

// 服务接入点批量创建设备
// /api/v1/device/service/access/batch [post]
func (*DeviceApi) CreateDeviceBatch(c *endpoint.Call) {
	var req model.BatchCreateDeviceReq
	if !BindAndValidate(c, &req) {
		return
	}
	userClaims := c.MustGet("claims").(*utils.UserClaims)
	data, err := service.GroupApp.Device.CreateDeviceBatch(req, userClaims)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", data)
}

// DeleteDevice 删除设备
// @Router   /api/v1/device/{id} [delete]
func (*DeviceApi) DeleteDevice(c *endpoint.Call) {
	id := c.Param("id")
	userClaims := c.MustGet("claims").(*utils.UserClaims)
	err := service.GroupApp.Device.DeleteDevice(id, userClaims)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", nil)
}

// UpdateDevice 更新设备
// @Router   /api/v1/device [put]
func (*DeviceApi) UpdateDevice(c *endpoint.Call) {
	var req model.UpdateDeviceReq
	if !BindAndValidate(c, &req) {
		return
	}
	userClaims := c.MustGet("claims").(*utils.UserClaims)
	data, err := service.GroupApp.Device.UpdateDevice(req, userClaims)
	if err != nil {
		c.Error(err)
		return
	}

	c.Set("data", data)
}

// ActiveDevice 激活设备
// @Router   /api/v1/device/active [put]
func (*DeviceApi) ActiveDevice(c *endpoint.Call) {
	var req model.ActiveDeviceReq
	if !BindAndValidate(c, &req) {
		return
	}

	device, err := service.GroupApp.Device.ActiveDevice(req)
	if err != nil {
		c.Error(err)
		return
	}

	c.Set("data", device)
}

// GetDevice 设备详情
// @Router   /api/v1/device/detail/{id} [get]
func (*DeviceApi) HandleDeviceByID(c *endpoint.Call) {
	id := c.Param("id")
	userClaims := c.MustGet("claims").(*utils.UserClaims)
	device, err := service.GroupApp.Device.GetDeviceByIDV1(id, userClaims)
	if err != nil {
		c.Error(err)
		return
	}

	c.Set("data", device)
}

// GetDeviceListByPage 分页查询设备
// @Router   /api/v1/device [get]
func (*DeviceApi) HandleDeviceListByPage(c *endpoint.Call) {
	var req model.GetDeviceListByPageReq
	if !BindAndValidate(c, &req) {
		return
	}
	userClaims := c.MustGet("claims").(*utils.UserClaims)
	list, err := service.GroupApp.Device.GetDeviceListByPage(&req, userClaims)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", list)
}

// @Tags     设备管理
// @Router   /api/v1/device/check/{deviceNumber} [get]
func (*DeviceApi) CheckDeviceNumber(c *endpoint.Call) {
	deviceNumber := c.Param("deviceNumber")
	ok, _ := service.GroupApp.Device.CheckDeviceNumber(deviceNumber)
	data := map[string]interface{}{"is_available": ok}
	c.Set("data", data)
}

// CreateDeviceTemplate 创建设备模版
// @Router   /api/v1/device/template [post]
func (*DeviceApi) CreateDeviceTemplate(c *endpoint.Call) {
	var req model.CreateDeviceTemplateReq
	if !BindAndValidate(c, &req) {
		return
	}
	userClaims := c.MustGet("claims").(*utils.UserClaims)
	data, err := service.GroupApp.DeviceTemplate.CreateDeviceTemplate(req, userClaims)
	if err != nil {
		c.Error(err)
		return
	}

	c.Set("data", data)
}

// UpdateDeviceTemplate 更新设备模版
// @Router   /api/v1/device/template [put]
func (*DeviceApi) UpdateDeviceTemplate(c *endpoint.Call) {
	var req model.UpdateDeviceTemplateReq
	if !BindAndValidate(c, &req) {
		return
	}
	userClaims := c.MustGet("claims").(*utils.UserClaims)
	data, err := service.GroupApp.DeviceTemplate.UpdateDeviceTemplate(req, userClaims)
	if err != nil {
		c.Error(err)
		return
	}

	c.Set("data", data)
}

// GetDeviceTemplateListByPage 分页获取设备模版
// @Router   /api/v1/device/template [get]
func (*DeviceApi) HandleDeviceTemplateListByPage(c *endpoint.Call) {
	var req model.GetDeviceTemplateListByPageReq
	if !BindAndValidate(c, &req) {
		return
	}
	userClaims := c.MustGet("claims").(*utils.UserClaims)
	data, err := service.GroupApp.DeviceTemplate.GetDeviceTemplateListByPage(req, userClaims)
	if err != nil {
		c.Error(err)
		return
	}

	serilizedData, err := utils.SerializeData(data, GetDeviceTemplateListData{})
	if err != nil {
		c.Error(errcode.WithData(errcode.CodeSystemError, map[string]interface{}{
			"error": err.Error(),
		}))
		return
	}

	c.Set("data", serilizedData)
}

// @Router   /api/v1/device/template/menu [get]
func (*DeviceApi) HandleDeviceTemplateMenu(c *endpoint.Call) {
	var req model.GetDeviceTemplateMenuReq
	if !BindAndValidate(c, &req) {
		return
	}
	userClaims := c.MustGet("claims").(*utils.UserClaims)
	data, err := service.GroupApp.DeviceTemplate.GetDeviceTemplateMenu(req, userClaims)
	if err != nil {
		c.Error(err)
		return
	}

	c.Set("data", data)
}

// HandleDeviceTemplateStats 获取设备物模型统计信息
// @Router   /api/v1/device/template/stats [get]
func (*DeviceApi) HandleDeviceTemplateStats(c *endpoint.Call) {
	var req model.GetDeviceTemplateStatsReq
	if !BindAndValidate(c, &req) {
		return
	}
	userClaims := c.MustGet("claims").(*utils.UserClaims)
	data, err := service.GroupApp.DeviceTemplate.GetDeviceTemplateStats(req, userClaims)
	if err != nil {
		c.Error(err)
		return
	}

	c.Set("data", data)
}

// HandleDeviceTemplateSelector 获取设备物模型选择器
// @Router   /api/v1/device/template/selector [get]
func (*DeviceApi) HandleDeviceTemplateSelector(c *endpoint.Call) {
	var req model.GetDeviceTemplateSelectorReq
	if !BindAndValidate(c, &req) {
		return
	}
	userClaims := c.MustGet("claims").(*utils.UserClaims)
	data, err := service.GroupApp.DeviceTemplate.GetDeviceTemplateSelector(req, userClaims)
	if err != nil {
		c.Error(err)
		return
	}

	c.Set("data", data)
}

// DeleteDeviceTemplate 删除设备模版
// @Router   /api/v1/device/template/{id} [delete]
func (*DeviceApi) DeleteDeviceTemplate(c *endpoint.Call) {
	id := c.Param("id")
	userClaims := c.MustGet("claims").(*utils.UserClaims)
	err := service.GroupApp.DeviceTemplate.DeleteDeviceTemplate(id, userClaims)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", nil)
}

// GetDeviceTemplate 获取设备模版详情
// @Router   /api/v1/device/template/detail/{id} [get]
func (*DeviceApi) HandleDeviceTemplateById(c *endpoint.Call) {
	id := c.Param("id")
	data, err := service.GroupApp.DeviceTemplate.GetDeviceTemplateById(id)
	if err != nil {
		c.Error(err)
		return
	}
	serilizedData, err := utils.SerializeData(data, DeviceTemplateReadSchema{})
	if err != nil {
		c.Error(errcode.WithData(errcode.CodeSystemError, map[string]interface{}{
			"error": err.Error(),
		}))
		return
	}
	c.Set("data", serilizedData)
}

// 根据设备id获取设备模板详情
// @Router   /api/v1/device/template/chart [get]
func (*DeviceApi) HandleDeviceTemplateByDeviceId(c *endpoint.Call) {
	deviceId := c.Query("device_id")
	if deviceId == "" {
		c.Error(errcode.WithData(errcode.CodeParamError, map[string]interface{}{
			"device_id": deviceId,
			"msg":       "device_id is required",
		}))
		return
	}
	data, err := service.GroupApp.DeviceTemplate.GetDeviceTemplateByDeviceId(deviceId)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", data)
}

// MarketLogin 登录市场获取 Token
// @Router   /api/v1/device/template/market/login [post]
func (*DeviceApi) MarketLogin(c *endpoint.Call) {
	var req model.MarketLoginReq
	if !BindAndValidate(c, &req) {
		return
	}

	client := service.NewMarketClient()
	loginRsp, err := client.Login(c, req.Username, req.Password)
	if err != nil {
		c.Error(errcode.NewWithMessage(errcode.CodeSystemError, err.Error()))
		return
	}

	c.Set("data", loginRsp)
}

// MarketRefresh refreshes an expired market access token.
// @Router   /api/v1/device/template/market/refresh [post]
func (*DeviceApi) MarketRefresh(c *endpoint.Call) {
	var req struct {
		RefreshToken string `json:"refresh_token" binding:"required"`
	}
	if !BindAndValidate(c, &req) {
		return
	}
	loginRsp, err := service.NewMarketClient().Refresh(c, req.RefreshToken)
	if err != nil {
		c.Error(errcode.NewWithMessage(errcode.CodeSystemError, err.Error()))
		return
	}
	c.Set("data", loginRsp)
}

// PublishToMarket 发布模板到市场
// @Router   /api/v1/device/template/market/publish [post]
func (*DeviceApi) PublishToMarket(c *endpoint.Call) {
	var req model.PublishToMarketReq
	if !BindAndValidate(c, &req) {
		return
	}
	userClaims := c.MustGet("claims").(*utils.UserClaims)
	publicOrigin, err := requestPublicOrigin(c)
	if err != nil {
		c.Error(errcode.WithData(errcode.CodeSystemError, err.Error()))
		return
	}

	// 调用服务层
	apiResp, err := service.GroupApp.DeviceTemplate.PublishToMarket(c.Request.Context(), req, userClaims, communitySessionAuthorization(c), publicOrigin)
	if err != nil {
		c.Error(err)
		return
	}

	c.Set("data", apiResp)
}

// ListMarketTemplates 获取市场模板列表
// @Router   /api/v1/device/template/market/list [get]
func (*DeviceApi) ListMarketTemplates(c *endpoint.Call) {
	var req model.MarketTemplateListReq
	if !BindAndValidate(c, &req) {
		return
	}

	var keyword, category, sortBy string
	if req.Keyword != nil {
		keyword = *req.Keyword
	}
	if req.Category != nil {
		category = *req.Category
	}
	if req.SortBy != nil {
		sortBy = *req.SortBy
	}
	if req.Page <= 0 {
		req.Page = 1
	}
	if req.PageSize <= 0 {
		req.PageSize = 20
	}

	client := service.NewMarketClient()
	data, err := client.ListMarketTemplates(c, keyword, category, sortBy, req.Page, req.PageSize)
	if err != nil {
		c.Error(errcode.WithData(errcode.CodeSystemError, map[string]interface{}{
			"error": "Failed to list market templates: " + err.Error(),
		}))
		return
	}
	c.Set("data", data)
}

// GetMarketTemplateDetail 获取市场模板详情
// @Router   /api/v1/device/template/market/detail/:market_id [get]
func (*DeviceApi) GetMarketTemplateDetail(c *endpoint.Call) {
	marketID := c.Param("market_id")
	if marketID == "" {
		c.Error(errcode.WithData(errcode.CodeParamError, "market_id is required"))
		return
	}

	client := service.NewMarketClient()
	data, err := client.GetMarketTemplateDetail(c, marketID)
	if err != nil {
		c.Error(errcode.WithData(errcode.CodeSystemError, map[string]interface{}{
			"error": "Failed to get market template detail: " + err.Error(),
		}))
		return
	}
	c.Set("data", data)
}

// InstallFromMarket 从市场安装模板
// @Router   /api/v1/device/template/market/install [post]
func (*DeviceApi) InstallFromMarket(c *endpoint.Call) {
	var req model.InstallFromMarketReq
	if !BindAndValidate(c, &req) {
		return
	}
	userClaims := c.MustGet("claims").(*utils.UserClaims)

	data, err := service.GroupApp.DeviceTemplate.InstallFromMarket(c.Request.Context(), req, userClaims, communitySessionAuthorization(c))
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", data)
}

// communitySessionAuthorization forwards the authenticated Community session
// credential to native APIs. The market access token is deliberately unrelated.
func communitySessionAuthorization(c *endpoint.Call) string {
	if token := strings.TrimSpace(c.GetHeader("x-token")); token != "" {
		if strings.HasPrefix(strings.ToLower(token), "bearer ") {
			return token
		}
		return "Bearer " + token
	}
	authorization := strings.TrimSpace(c.GetHeader("Authorization"))
	if strings.HasPrefix(strings.ToLower(authorization), "bearer ") {
		return authorization
	}
	return ""
}

// CreateDeviceGroup 创建设备分组
// @Router   /api/v1/device/group [post]
func (*DeviceApi) CreateDeviceGroup(c *endpoint.Call) {
	var req model.CreateDeviceGroupReq
	if !BindAndValidate(c, &req) {
		return
	}
	userClaims := c.MustGet("claims").(*utils.UserClaims)
	err := service.GroupApp.DeviceGroup.CreateDeviceGroup(req, userClaims)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", nil)
}

// DeleteDeviceGroup 删除设备分组
// @Router   /api/v1/device/group/{id} [delete]
func (*DeviceApi) DeleteDeviceGroup(c *endpoint.Call) {
	id := c.Param("id")
	userClaims := c.MustGet("claims").(*utils.UserClaims)
	err := service.GroupApp.DeviceGroup.DeleteDeviceGroup(id, userClaims)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", nil)
}

// UpdateDeviceGroup 修改设备分组
// @Router   /api/v1/device/group [put]
func (*DeviceApi) UpdateDeviceGroup(c *endpoint.Call) {
	var req model.UpdateDeviceGroupReq
	if !BindAndValidate(c, &req) {
		return
	}
	userClaims := c.MustGet("claims").(*utils.UserClaims)
	err := service.GroupApp.DeviceGroup.UpdateDeviceGroup(req, userClaims)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", nil)
}

// GetDeviceGroupByPage 分页获取设备分组
// @Router   /api/v1/device/group [get]
func (*DeviceApi) HandleDeviceGroupByPage(c *endpoint.Call) {
	var req model.GetDeviceGroupsListByPageReq
	if !BindAndValidate(c, &req) {
		return
	}
	userClaims := c.MustGet("claims").(*utils.UserClaims)
	data, err := service.GroupApp.DeviceGroup.GetDeviceGroupListByPage(req, userClaims)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", data)
}

// GetDeviceGroupByTree 获取设备分组树
// @Router   /api/v1/device/group/tree [get]
func (*DeviceApi) HandleDeviceGroupByTree(c *endpoint.Call) {
	userClaims := c.MustGet("claims").(*utils.UserClaims)
	data, err := service.GroupApp.DeviceGroup.GetDeviceGroupByTree(userClaims)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", data)
}

// HandleDeviceGroupCounts 获取租户设备总数和未分组设备数
// @Router   /api/v1/device/group/counts [get]
func (*DeviceApi) HandleDeviceGroupCounts(c *endpoint.Call) {
	userClaims := c.MustGet("claims").(*utils.UserClaims)
	data, err := service.GroupApp.DeviceGroup.GetDeviceGroupCounts(userClaims)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", data)
}

// GetDeviceGroupByDetail 获取设备分组详情
// @Router   /api/v1/device/group/detail/{id} [get]
func (*DeviceApi) HandleDeviceGroupByDetail(c *endpoint.Call) {
	id := c.Param("id")
	userClaims := c.MustGet("claims").(*utils.UserClaims)
	data, err := service.GroupApp.DeviceGroup.GetDeviceGroupDetail(id, userClaims)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", data)
}

// CreateDeviceGroupRelation 创建设备分组关系
// @Router   /api/v1/device/group/relation [post]
func (*DeviceApi) CreateDeviceGroupRelation(c *endpoint.Call) {
	var req model.CreateDeviceGroupRelationReq
	if !BindAndValidate(c, &req) {
		return
	}
	userClaims := c.MustGet("claims").(*utils.UserClaims)
	err := service.GroupApp.DeviceGroup.CreateDeviceGroupRelation(req, userClaims)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", nil)
}

// DeleteDeviceGroupRelation 删除设备分组关系
// @Router   /api/v1/device/group/relation [delete]
func (*DeviceApi) DeleteDeviceGroupRelation(c *endpoint.Call) {
	var req model.DeleteDeviceGroupRelationReq
	if !BindAndValidate(c, &req) {
		return
	}
	userClaims := c.MustGet("claims").(*utils.UserClaims)
	err := service.GroupApp.DeviceGroup.DeleteDeviceGroupRelation(req.GroupId, req.DeviceId, userClaims)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", nil)
}

// GetDeviceGroupRelation 获取设备分组关系
// @Router   /api/v1/device/group/relation/list [get]
func (*DeviceApi) HandleDeviceGroupRelation(c *endpoint.Call) {
	var req model.GetDeviceListByGroup
	if !BindAndValidate(c, &req) {
		return
	}
	userClaims := c.MustGet("claims").(*utils.UserClaims)
	data, err := service.GroupApp.DeviceGroup.GetDeviceGroupRelation(req, userClaims)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", data)
}

// GetDeviceGroupListByDeviceId 获取设备所属分组列表
// @Router   /api/v1/device/group/relation [get]
func (*DeviceApi) HandleDeviceGroupListByDeviceId(c *endpoint.Call) {
	var req model.GetDeviceGroupListByDeviceIdReq
	if !BindAndValidate(c, &req) {
		return
	}
	userClaims := c.MustGet("claims").(*utils.UserClaims)
	data, err := service.GroupApp.DeviceGroup.GetDeviceGroupByDeviceId(req.DeviceId, userClaims)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", data)
}

// 移除子设备
// /api/v1/device/sub-remove
func (*DeviceApi) RemoveSubDevice(c *endpoint.Call) {
	var req model.RemoveSonDeviceReq
	if !BindAndValidate(c, &req) {
		return
	}
	userClaims := c.MustGet("claims").(*utils.UserClaims)
	err := service.GroupApp.Device.RemoveSubDevice(req.SubDeviceId, userClaims)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", nil)
}

// GetTenantDeviceList
// @AUTHOR:zxq
// @DATE: 2024-04-06 18:04
// @DESCRIPTIONS: 获得租户下设备列表
// /api/v1/device/tenant/list [get]
func (*DeviceApi) HandleTenantDeviceList(c *endpoint.Call) {
	var req model.GetDeviceMenuReq
	if !BindAndValidate(c, &req) {
		return
	}
	userClaims := c.MustGet("claims").(*utils.UserClaims)
	data, err := service.GroupApp.Device.GetTenantDeviceList(&req, userClaims.TenantID)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", data)
}

// GetDeviceList
// @AUTHOR:zxq
// @DATE: 2024-04-07 17:04
// @DESCRIPTIONS: 获得未绑定的设备列表（支持网关设备和子设备，可通过device_type参数过滤）
// /api/v1/device/list [get]
func (*DeviceApi) HandleDeviceList(c *endpoint.Call) {
	var req model.GetUnboundGatewaySubDeviceReq
	if !BindAndValidate(c, &req) {
		return
	}
	userClaims := c.MustGet("claims").(*utils.UserClaims)
	data, err := service.GroupApp.Device.GetDeviceList(c, userClaims, &req)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", data)
}

// CreateSonDevice
// @AUTHOR:zxq
// @DATE: 2024-04-07 17:04
// @DESCRIPTIONS: 添加子设备
// /api/v1/device/son/add
func (*DeviceApi) CreateSonDevice(c *endpoint.Call) {
	var param model.CreateSonDeviceRes
	if !BindAndValidate(c, &param) {
		return
	}

	err := service.GroupApp.Device.CreateSonDevice(c, &param, c.MustGet("claims").(*utils.UserClaims))
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", nil)
}

// DeviceConnectForm
// @AUTHOR:zxq
// @DATE: 2024-04-08 20:04
// @DESCRIPTIONS: 连接-凭单
// /api/v1/device/connect/form
func (*DeviceApi) DeviceConnectForm(c *endpoint.Call) {
	var param model.DeviceConnectFormReq
	if !BindAndValidate(c, &param) {
		return
	}
	list, err := service.GroupApp.Device.DeviceConnectForm(c, &param)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", list)
}

// DeviceConnect
// @AUTHOR:zxq
// @DATE: 2024-04-09 16:04
// @DESCRIPTIONS: 连接
// /api/v1/device/connect/info
func (*DeviceApi) DeviceConnect(c *endpoint.Call) {
	var param model.DeviceConnectFormReq
	if !BindAndValidate(c, &param) {
		return
	}
	// 获取语言设置
	lang := c.Request.Header.Get("Accept-Language")
	if lang == "" {
		lang = "zh_CN"
	}

	list, err := service.GroupApp.Device.DeviceConnect(c, &param, lang)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", list)
}

// UpdateDeviceVoucher
// @AUTHOR:zxq
// @DATE: 2024-04-15 16:04
// @DESCRIPTIONS: 更新
// /api/v1/device/update/voucher [post]
func (*DeviceApi) UpdateDeviceVoucher(c *endpoint.Call) {
	var param model.UpdateDeviceVoucherReq
	if !BindAndValidate(c, &param) {
		return
	}
	voucher, err := service.GroupApp.Device.UpdateDeviceVoucher(c, &param)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", voucher)
}

// GetSubList
// @AUTHOR:wzc
// @DATE: 2024-03-15 16:04
// @DESCRIPTIONS: 更新
// /api/v1/device/sub-list/{id}
func (*DeviceApi) HandleSubList(c *endpoint.Call) {
	var req model.PageReq
	parant_id := c.Param("id")
	if parant_id == "" {
		c.Error(errcode.WithData(errcode.CodeParamError, map[string]interface{}{
			"msg": "no parant_id",
		}))
		return
	}
	if !BindAndValidate(c, &req) {
		return
	}
	userClaims := c.MustGet("claims").(*utils.UserClaims)
	list, total, err := service.GroupApp.Device.GetSubList(c, parant_id, int64(req.Page), int64(req.PageSize), userClaims)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", map[string]interface{}{
		"total": total,
		"list":  list,
	})
}

// /api/v1/device/metrics/{id}
func (*DeviceApi) HandleMetrics(c *endpoint.Call) {
	id := c.Param("id")
	list, err := service.GroupApp.Device.GetMetrics(c.Request.Context(), id, c.MustGet("claims").(*utils.UserClaims), communitySessionAuthorization(c))
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", list)
}

// GetActionByDeviceID
// 单设备动作选择下拉菜单
// /api/v1/device/metrics/menu [get]
func (*DeviceApi) HandleActionByDeviceID(c *endpoint.Call) {
	var param model.GetActionByDeviceIDReq
	if !BindAndValidate(c, &param) {
		return
	}
	list, err := service.GroupApp.Device.GetActionByDeviceID(c.Request.Context(), param.DeviceID, c.MustGet("claims").(*utils.UserClaims), communitySessionAuthorization(c))
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", list)
}

// GetConditionByDeviceID
// 单设备动作选择下拉菜单
// /api/v1/device/metrics/condition/menu [get]
func (*DeviceApi) HandleConditionByDeviceID(c *endpoint.Call) {
	var param model.GetActionByDeviceIDReq
	if !BindAndValidate(c, &param) {
		return
	}
	list, err := service.GroupApp.Device.GetConditionByDeviceID(c.Request.Context(), param.DeviceID, c.MustGet("claims").(*utils.UserClaims), communitySessionAuthorization(c))
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", list)
}

// /api/v1/device/map/telemetry/{id}
func (*DeviceApi) HandleMapTelemetry(c *endpoint.Call) {
	id := c.Param("id")
	if !authorizeHTTPDeviceReads(c, []string{id}) {
		return
	}
	data, err := service.GroupApp.Device.GetMapTelemetry(id)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", data)
}

// 有模板且有图表配置的设备下拉列表
// /api/v1/device/template/chart/select
func (*DeviceApi) HandleDeviceTemplateChartSelect(c *endpoint.Call) {
	userClaims := c.MustGet("claims").(*utils.UserClaims)
	list, err := service.GroupApp.Device.GetDeviceTemplateChartSelect(userClaims)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", list)
}

// 更换设备配置UpdateDeviceConfig
// /api/v1/device/update/config [put]
func (*DeviceApi) UpdateDeviceConfig(c *endpoint.Call) {
	var param model.ChangeDeviceConfigReq
	if !BindAndValidate(c, &param) {
		return
	}
	err := service.GroupApp.Device.UpdateDeviceConfig(&param, c.MustGet("claims").(*utils.UserClaims))
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", nil)
}

// /api/v1/device/online/status/{id} [get]
func (*DeviceApi) HandleDeviceOnlineStatus(c *endpoint.Call) {
	id := c.Param("id")
	data, err := service.GroupApp.Device.GetDeviceOnlineStatus(id)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", data)
}

func (*DeviceApi) GatewayRegister(c *endpoint.Call) {
	var req model.GatewayRegisterReq
	if !BindAndValidate(c, &req) {
		return
	}
	data, err := service.GroupApp.Device.GatewayRegister(req)
	if err != nil {
		c.Error(err)
		return
	}

	c.Set("data", data)
}

func (*DeviceApi) GatewaySubRegister(c *endpoint.Call) {
	var req model.DeviceRegisterReq
	if !BindAndValidate(c, &req) {
		logrus.Warningf("GatewaySubRegister:%#v", req)
		return
	}
	logrus.Warningf("GatewaySubRegister:%#v", req)
	data, err := service.GroupApp.Device.GatewayDeviceRegister(req)
	if err != nil {
		c.Error(err)
		return
	}

	c.Set("data", data)
}

// 设备单指标图表数据查询
// /api/v1/device/metrics/chart [get]
func (*DeviceApi) HandleDeviceMetricsChart(c *endpoint.Call) {
	var param model.GetDeviceMetricsChartReq
	if !BindAndValidate(c, &param) {
		return
	}

	userClaims := c.MustGet("claims").(*utils.UserClaims)

	if !authorizeHTTPDeviceReads(c, []string{param.DeviceID}) {
		return
	}
	data, err := service.GroupApp.Device.GetDeviceMetricsChart(&param, userClaims)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", data)
}

// 设备选择器
// /api/v1/device/selector [get]
func (*DeviceApi) HandleDeviceSelector(c *endpoint.Call) {
	var req model.DeviceSelectorReq
	if !BindAndValidate(c, &req) {
		return
	}

	userClaims := c.MustGet("claims").(*utils.UserClaims)
	list, err := service.GroupApp.Device.GetDeviceSelector(req, userClaims)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", list)
}

// 获取租户下最近上报数据的三个设备的遥测数据
// /api/v1/device/telemetry/latest [get]
func (*DeviceApi) HandleTenantTelemetryData(c *endpoint.Call) {
	value, exists := c.Get("claims")
	userClaims, ok := value.(*utils.UserClaims)
	if !exists || !ok || userClaims == nil {
		c.Error(errcode.New(errcode.CodeNoPermission))
		return
	}

	data, err := service.GroupApp.Device.GetTenantTelemetryData(userClaims.TenantID)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", data)
}

// GetDeviceDiagnostics 获取设备诊断数据
// @Router   /api/v1/devices/{device_id}/diagnostics [get]
func (*DeviceApi) GetDeviceDiagnostics(c *endpoint.Call) {
	deviceID := c.Param("device_id")
	if deviceID == "" {
		c.Error(errcode.WithData(errcode.CodeParamError, "device_id is required"))
		return
	}

	c.Header("Cache-Control", "no-store")
	value, _ := c.Get("claims")
	claims, _ := value.(*utils.UserClaims)
	if claims == nil || claims.Delegated || (claims.Authority != "TENANT_ADMIN" && claims.Authority != "SYS_ADMIN") ||
		service.GroupApp.Device.AuthorizeWebSocketDeviceRead(claims, []string{deviceID}) != nil {
		c.Error(errcode.New(errcode.CodeNoPermission))
		return
	}

	collector := diagnostics.GetInstance()
	data, err := collector.GetDiagnostics(deviceID)
	if err != nil {
		// 如果未初始化或数据不存在，返回空数据
		if err == diagnostics.ErrNotInitialized {
			c.Set("data", &diagnostics.DiagnosticsResponse{
				DeviceID:       deviceID,
				Stats:          nil,
				RecentFailures: []diagnostics.FailureRecord{},
			})
			return
		}
		c.Error(errcode.WithData(errcode.CodeSystemError, err.Error()))
		return
	}

	c.Set("data", data)
}

// GetDeviceStatusHistory 获取设备状态历史记录
// @Router   /api/v1/device/status/history [get]
func (*DeviceApi) GetDeviceStatusHistory(c *endpoint.Call) {
	var req model.GetDeviceStatusHistoryReq
	if !BindAndValidate(c, &req) {
		return
	}
	userClaims := c.MustGet("claims").(*utils.UserClaims)
	data, err := service.GroupApp.Device.GetDeviceStatusHistory(&req, userClaims)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", data)
}

// PublishBundleDraft 发布 Bundle 草稿到市场
// @Router   /api/v1/device/market/bundles/publish-draft [post]
func (*DeviceApi) PublishBundleDraft(c *endpoint.Call) {
	var req model.PublishDraftRequest
	if !BindAndValidate(c, &req) {
		return
	}
	userClaims := c.MustGet("claims").(*utils.UserClaims)

	// 调用服务层
	publishService := service.NewMarketBundlePublish()
	response, precheckReport, err := publishService.PublishDraft(c.Request.Context(), req, userClaims)
	if err != nil {
		// 如果有预检报告，返回预检报告而不是直接报错
		if precheckReport != nil && !precheckReport.Passed {
			c.Set("data", map[string]any{
				"precheckReport": precheckReport,
			})
			c.Set("code", errcode.CodeParamError)
			return
		}
		c.Error(err)
		return
	}

	c.Set("data", map[string]any{
		"bundleKey":      response.BundleKey,
		"version":        response.Version,
		"contentHash":    response.ContentHash,
		"status":         response.Status,
		"versionId":      response.VersionID,
		"targetState":    response.TargetState,
		"precheckReport": precheckReport,
	})
}

// AnalyzeDashboardBundle 分析一个看板引用的真实设备及字段
// @Router /api/v1/device/market/dashboard-bundles/analyze [post]
func (*DeviceApi) AnalyzeDashboardBundle(c *endpoint.Call) {
	var req model.AnalyzeDashboardBundleRequest
	if !BindAndValidate(c, &req) {
		return
	}
	authorization, err := dashboardExportAuthorization(c)
	if err != nil {
		c.Error(err)
		return
	}
	thingsVisBaseURL, err := thingsVisPublicAPIBaseURL(c)
	if err != nil {
		c.Error(errcode.WithData(errcode.CodeSystemError, err.Error()))
		return
	}
	claims := c.MustGet("claims").(*utils.UserClaims)
	result, err := service.NewMarketDashboardBundleService(thingsVisBaseURL).Analyze(
		c.Request.Context(),
		req.DashboardID,
		authorization,
		claims,
	)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", result)
}

// PublishDashboardBundle 发布一个看板商品并进入人工审核
// @Router /api/v1/device/market/dashboard-bundles [post]
func (*DeviceApi) PublishDashboardBundle(c *endpoint.Call) {
	var req model.PublishDashboardBundleRequest
	if !BindAndValidate(c, &req) {
		return
	}
	authorization, err := dashboardExportAuthorization(c)
	if err != nil {
		c.Error(err)
		return
	}
	thingsVisBaseURL, err := thingsVisPublicAPIBaseURL(c)
	if err != nil {
		c.Error(errcode.WithData(errcode.CodeSystemError, err.Error()))
		return
	}
	claims := c.MustGet("claims").(*utils.UserClaims)
	result, err := service.NewMarketDashboardBundleService(thingsVisBaseURL).Publish(
		c.Request.Context(),
		&req,
		authorization,
		claims,
	)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", result)
}

// InstallBundleFromMarket 从市场安装 Bundle
// @Router   /api/v1/device/market/bundles/install [post]
func (*DeviceApi) InstallBundleFromMarket(c *endpoint.Call) {
	var req model.InstallBundleRequest
	if !BindAndValidate(c, &req) {
		return
	}
	userClaims := c.MustGet("claims").(*utils.UserClaims)

	response, err := service.InstallMarketBundleWithSelectedOwner(c.Request.Context(), &req, userClaims, c.GetHeader("x-token"))
	if err != nil {
		c.Error(err)
		return
	}

	c.Set("data", response)
}

// DownloadDashboardTemplateFromMarket downloads reusable templates and their
// device-template dependencies without creating runtime dashboards.
// @Router /api/v1/device/market/bundles/download [post]
func (*DeviceApi) DownloadDashboardTemplateFromMarket(c *endpoint.Call) {
	var req model.DownloadDashboardTemplateRequest
	if !BindAndValidate(c, &req) {
		return
	}
	claims := c.MustGet("claims").(*utils.UserClaims)
	result, err := service.NewDashboardTemplateService().Download(c.Request.Context(), &req, claims)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", result)
}

// ListLocalDashboardTemplates lists tenant-owned reusable dashboard templates.
// @Router /api/v1/device/dashboard-templates [get]
func (*DeviceApi) ListLocalDashboardTemplates(c *endpoint.Call) {
	var req model.ListLocalDashboardTemplatesRequest
	if !BindAndValidate(c, &req) {
		return
	}
	claims := c.MustGet("claims").(*utils.UserClaims)
	result, err := service.NewDashboardTemplateService().List(c.Request.Context(), claims.TenantID, &req)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", result)
}

// ListDashboardTemplateCompatibleDevices resolves compatible real devices from
// the locally installed device template IDs.
// @Router /api/v1/device/dashboard-templates/:id/compatible-devices [get]
func (*DeviceApi) ListDashboardTemplateCompatibleDevices(c *endpoint.Call) {
	templateID := c.Param("id")
	if templateID == "" {
		c.Error(errcode.WithData(errcode.CodeParamError, "dashboard template ID is required"))
		return
	}
	claims := c.MustGet("claims").(*utils.UserClaims)
	result, err := service.NewDashboardTemplateService().CompatibleDevices(
		c.Request.Context(),
		claims.TenantID,
		templateID,
	)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", result)
}

// CreateDashboardFromLocalTemplate binds compatible real devices and creates a
// concrete ThingsVis dashboard.
// @Router /api/v1/device/dashboard-templates/:id/instances [post]
func (*DeviceApi) CreateDashboardFromLocalTemplate(c *endpoint.Call) {
	templateID := c.Param("id")
	if templateID == "" {
		c.Error(errcode.WithData(errcode.CodeParamError, "dashboard template ID is required"))
		return
	}
	var req model.CreateDashboardTemplateInstanceRequest
	if !BindAndValidate(c, &req) {
		return
	}
	thingsVisBaseURL, err := thingsVisPublicAPIBaseURL(c)
	if err != nil {
		c.Error(errcode.WithData(errcode.CodeSystemError, err.Error()))
		return
	}
	claims := c.MustGet("claims").(*utils.UserClaims)
	result, err := service.NewDashboardTemplateServiceWithThingsVisBaseURL(thingsVisBaseURL).CreateInstance(
		c.Request.Context(),
		claims.TenantID,
		claims.ID,
		templateID,
		c.GetHeader("Authorization"),
		&req,
	)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", result)
}

// GetBundleInstallStatus 获取 Bundle 安装状态
// @Router   /api/v1/device/market/bundles/install/:id [get]
// ListMarketBundles lists published dashboard templates from Horizon.
// @Router /api/v1/device/market/bundles [get]
func (*DeviceApi) ListMarketBundles(c *endpoint.Call) {
	var req model.MarketBundleListQuery
	if !BindAndValidate(c, &req) {
		return
	}
	result, err := service.NewMarketBundleCatalogService().List(c.Request.Context(), req)
	if err != nil {
		c.Error(errcode.WithData(errcode.CodeSystemError, err.Error()))
		return
	}
	c.Set("data", result)
}

// GetMarketBundleDetail returns a safe dashboard-template catalog projection.
// @Router /api/v1/device/market/bundles/:bundleKey [get]
func (*DeviceApi) GetMarketBundleDetail(c *endpoint.Call) {
	bundleKey := c.Param("bundleKey")
	if bundleKey == "" {
		c.Error(errcode.WithData(errcode.CodeParamError, "bundle key is required"))
		return
	}
	result, err := service.NewMarketBundleCatalogService().Detail(c.Request.Context(), bundleKey)
	if err != nil {
		c.Error(errcode.WithData(errcode.CodeSystemError, err.Error()))
		return
	}
	c.Set("data", result)
}

// GetMarketBundlePrecheck returns device roles and compatibility requirements.
// @Router /api/v1/device/market/bundles/:bundleKey/precheck [get]
func (*DeviceApi) GetMarketBundlePrecheck(c *endpoint.Call) {
	bundleKey := c.Param("bundleKey")
	if bundleKey == "" {
		c.Error(errcode.WithData(errcode.CodeParamError, "bundle key is required"))
		return
	}
	result, err := service.NewMarketBundleCatalogService().Precheck(c.Request.Context(), bundleKey, c.Query("version"))
	if err != nil {
		c.Error(errcode.WithData(errcode.CodeSystemError, err.Error()))
		return
	}
	c.Set("data", result)
}

func (*DeviceApi) GetBundleInstallStatus(c *endpoint.Call) {
	installID := c.Param("id")
	if installID == "" {
		c.Error(errcode.WithData(errcode.CodeParamError, "installation ID is required"))
		return
	}
	userClaims := c.MustGet("claims").(*utils.UserClaims)

	response, err := service.GetSelectedMarketInstallation(c.Request.Context(), installID, userClaims, c.GetHeader("x-token"))
	if err != nil {
		c.Error(err)
		return
	}

	c.Set("data", response)
}

// UpdateBundleBinding 更新 Bundle 设备绑定
// @Router   /api/v1/device/market/bundles/install/:id/bindings [put]
func (*DeviceApi) UpdateBundleBinding(c *endpoint.Call) {
	installID := c.Param("id")
	if installID == "" {
		c.Error(errcode.WithData(errcode.CodeParamError, "installation ID is required"))
		return
	}

	var req model.UpdateBindingRequest
	if !BindAndValidate(c, &req) {
		return
	}
	userClaims := c.MustGet("claims").(*utils.UserClaims)

	installService := service.NewMarketBundleInstallService()
	err := installService.UpdateDeviceBinding(c.Request.Context(), installID, userClaims.TenantID, &req)
	if err != nil {
		c.Error(err)
		return
	}

	c.Set("data", map[string]any{"message": "binding updated"})
}

// RetryBundleInstall 重试失败的 Bundle 安装
// @Router   /api/v1/device/market/bundles/install/:id/retry [post]
func (*DeviceApi) RetryBundleInstall(c *endpoint.Call) {
	installID := c.Param("id")
	if installID == "" {
		c.Error(errcode.WithData(errcode.CodeParamError, "installation ID is required"))
		return
	}

	var req model.RetryInstallationRequest
	if !BindAndValidate(c, &req) {
		return
	}
	userClaims := c.MustGet("claims").(*utils.UserClaims)

	installService := service.NewMarketBundleInstallService()
	response, err := installService.RetryInstallation(c.Request.Context(), installID, userClaims.TenantID, &req)
	if err != nil {
		c.Error(err)
		return
	}

	c.Set("data", response)
}

// CompensateBundleInstall 补偿（清理）失败的 Bundle 安装
// @Router   /api/v1/device/market/bundles/install/:id/compensate [post]
func (*DeviceApi) CompensateBundleInstall(c *endpoint.Call) {
	installID := c.Param("id")
	if installID == "" {
		c.Error(errcode.WithData(errcode.CodeParamError, "installation ID is required"))
		return
	}
	userClaims := c.MustGet("claims").(*utils.UserClaims)

	installService := service.NewMarketBundleInstallService()
	err := installService.CompensateInstallation(c.Request.Context(), installID, userClaims.TenantID)
	if err != nil {
		c.Error(err)
		return
	}

	c.Set("data", map[string]any{"message": "compensation completed"})
}

// ListBundleInstallations 列出租户的 Bundle 安装记录
// @Router   /api/v1/device/market/bundles/installations [get]
func (*DeviceApi) ListBundleInstallations(c *endpoint.Call) {
	var req model.ListInstallationsRequest
	if !BindAndValidate(c, &req) {
		return
	}
	userClaims := c.MustGet("claims").(*utils.UserClaims)

	installService := service.NewMarketBundleInstallService()
	response, err := installService.ListInstallations(c.Request.Context(), userClaims.TenantID, &req)
	if err != nil {
		c.Error(err)
		return
	}

	c.Set("data", response)
}

// CreatePortableHTTPServiceAccess is an explicit tenant-local setup operation,
// never called automatically on market installation.
func (*DeviceApi) CreatePortableHTTPServiceAccess(c *endpoint.Call) {
	var req model.CreatePortableHTTPServiceAccessReq
	if !BindAndValidate(c, &req) {
		return
	}
	claims := c.MustGet("claims").(*utils.UserClaims)
	data, err := service.GroupApp.DeviceTemplate.CreatePortableHTTPServiceAccess(c.Request.Context(), req, claims, communitySessionAuthorization(c))
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", data)
}
