package apps

import (
	"project/internal/api"

	"project/pkg/endpoint"
)

type Logo struct {
}

func (*Logo) Init(Router *endpoint.Scope) {
	url := Router.Group("logo")
	{
		// 改
		url.PUT("", api.Controllers.LogoApi.UpdateLogo)

		// 查 已移动不用验证token
		// url.GET("", api.Controllers.LogoApi.GetLogoList)
	}
}
