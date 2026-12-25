package apps

import (
	"project/internal/api"

	"project/pkg/endpoint"
)

type OperationLog struct{}

func (*OperationLog) Init(Router *endpoint.Scope) {
	url := Router.Group("operation_logs")
	{
		// 分页查询
		url.GET("", api.Controllers.OperationLogsApi.HandleListByPage)
	}
}
