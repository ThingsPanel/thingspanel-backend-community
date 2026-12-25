package api

import (
	model "project/internal/model"
	service "project/internal/service"
	utils "project/pkg/utils"

	"project/pkg/endpoint"
)

type DashboardMenuApi struct{}

func (*DashboardMenuApi) GetDashboardMenu(c *endpoint.Call) {
	dashboardID := c.Param("dashboardId")
	userClaims := c.MustGet("claims").(*utils.UserClaims)

	data, err := service.GroupApp.DashboardMenu.GetTenantDashboardMenu(userClaims.TenantID, dashboardID)
	if err != nil {
		c.Error(err)
		return
	}

	c.Set("data", data)
}

func (*DashboardMenuApi) SaveDashboardMenu(c *endpoint.Call) {
	dashboardID := c.Param("dashboardId")
	var req model.UpsertTenantDashboardMenuReq
	if !BindAndValidate(c, &req) {
		return
	}

	userClaims := c.MustGet("claims").(*utils.UserClaims)
	data, err := service.GroupApp.DashboardMenu.UpsertTenantDashboardMenu(userClaims, dashboardID, &req)
	if err != nil {
		c.Error(err)
		return
	}

	c.Set("data", data)
}

func (*DashboardMenuApi) DeleteDashboardMenu(c *endpoint.Call) {
	dashboardID := c.Param("dashboardId")
	userClaims := c.MustGet("claims").(*utils.UserClaims)

	err := service.GroupApp.DashboardMenu.DeleteTenantDashboardMenu(userClaims.TenantID, dashboardID)
	if err != nil {
		c.Error(err)
		return
	}

	c.Set("data", nil)
}
