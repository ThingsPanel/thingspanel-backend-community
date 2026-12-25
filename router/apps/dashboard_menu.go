package apps

import (
	"project/internal/api"

	"project/pkg/endpoint"
)

type DashboardMenu struct{}

func (*DashboardMenu) Init(Router *endpoint.Scope) {
	url := Router.Group("dashboard-menu")
	{
		url.GET(":dashboardId", api.Controllers.DashboardMenuApi.GetDashboardMenu)
		url.PUT(":dashboardId", api.Controllers.DashboardMenuApi.SaveDashboardMenu)
		url.DELETE(":dashboardId", api.Controllers.DashboardMenuApi.DeleteDashboardMenu)
	}
}
