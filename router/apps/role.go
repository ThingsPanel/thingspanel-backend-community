package apps

import (
	"project/internal/api"

	"project/pkg/endpoint"
)

type Role struct {
}

func (*Role) Init(Router *endpoint.Scope) {
	url := Router.Group("role")
	{
		// 增
		url.POST("", api.Controllers.RoleApi.CreateRole)

		// 删
		url.DELETE(":id", api.Controllers.RoleApi.DeleteRole)

		// 改
		url.PUT("", api.Controllers.RoleApi.UpdateRole)

		// 查
		url.GET("", api.Controllers.RoleApi.HandleRoleListByPage)
	}
}
