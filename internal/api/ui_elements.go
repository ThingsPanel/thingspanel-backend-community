package api

import (
	model "project/internal/model"
	service "project/internal/service"
	"project/pkg/errcode"
	utils "project/pkg/utils"

	"project/pkg/endpoint"
)

type UiElementsApi struct{}

// CreateUiElements 创建ui元素控制
// @Router   /api/v1/ui_elements [post]
func (*UiElementsApi) CreateUiElements(c *endpoint.Call) {
	var req model.CreateUiElementsReq
	if !BindAndValidate(c, &req) {
		return
	}
	err := service.GroupApp.UiElements.CreateUiElements(&req)
	if err != nil {
		c.Error(err)
		return
	}

	c.Set("data", nil)
}

// UpdateUiElements 更新ui元素控制
// @Router   /api/v1/ui_elements [put]
func (*UiElementsApi) UpdateUiElements(c *endpoint.Call) {
	var req model.UpdateUiElementsReq
	if !BindAndValidate(c, &req) {
		return
	}

	if req.ElementType == nil && req.Authority == nil {
		c.Error(errcode.WithData(errcode.CodeParamError, map[string]interface{}{
			"element_type": "element_type or authority is required",
		}))
		return
	}

	err := service.GroupApp.UiElements.UpdateUiElements(&req)
	if err != nil {
		c.Error(err)
		return
	}

	c.Set("data", nil)
}

// DeleteUiElements 删除ui元素控制
// @Router   /api/v1/ui_elements/{id} [delete]
func (*UiElementsApi) DeleteUiElements(c *endpoint.Call) {
	id := c.Param("id")
	err := service.GroupApp.UiElements.DeleteUiElements(id)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", nil)
}

// ServeUiElementsListByPage ui元素控制分页查询
// @Router   /api/v1/ui_elements [get]
func (*UiElementsApi) ServeUiElementsListByPage(c *endpoint.Call) {
	var req model.ServeUiElementsListByPageReq
	if !BindAndValidate(c, &req) {
		return
	}

	UiElementsList, err := service.GroupApp.UiElements.ServeUiElementsListByPage(&req)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", UiElementsList)
}

// ServeUiElementsListByPage 根据用户权限查询ui元素
// @Router   /api/v1/ui_elements/menu [get]
func (*UiElementsApi) ServeUiElementsListByAuthority(c *endpoint.Call) {
	var userClaims = c.MustGet("claims").(*utils.UserClaims)

	uiElementsList, err := service.GroupApp.UiElements.ServeUiElementsListByAuthority(userClaims)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", uiElementsList)
}

// 菜单权限配置表单
// /api/v1/ui_elements/select/form GET
func (*UiElementsApi) ServeUiElementsListByTenant(c *endpoint.Call) {
	uiElementsList, err := service.GroupApp.UiElements.GetTenantUiElementsList()
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", uiElementsList)
}
