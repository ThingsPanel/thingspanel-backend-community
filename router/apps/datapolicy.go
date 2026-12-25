package apps

import (
	"project/internal/api"

	"project/pkg/endpoint"
)

type DataPolicy struct {
}

func (*DataPolicy) Init(Router *endpoint.Scope) {
	url := Router.Group("datapolicy")
	{
		// 改
		url.PUT("", api.Controllers.DataPolicyApi.UpdateDataPolicy)

		// 查
		url.GET("", api.Controllers.DataPolicyApi.HandleDataPolicyListByPage)
	}
}
