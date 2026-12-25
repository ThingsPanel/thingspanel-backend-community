package apps

import (
	"project/internal/api"

	"project/pkg/endpoint"
)

type SysFunction struct{}

func (*SysFunction) Init(Router *endpoint.Scope) {
	url := Router.Group("sys_function")
	{
		// 改
		url.PUT(":id", api.Controllers.SysFunctionApi.UpdateSysFcuntion)

	}
}
