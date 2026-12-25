package apps

import (
	"project/internal/api"

	"project/pkg/endpoint"
)

type UpLoad struct{}

func (*UpLoad) Init(Router *endpoint.Scope) {
	uploadapi := Router.Group("file")
	{
		// 文件上传
		uploadapi.POST("up", api.Controllers.UpLoadApi.UpFile)
	}
}
