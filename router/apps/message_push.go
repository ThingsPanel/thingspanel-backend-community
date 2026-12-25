package apps

import (
	"project/internal/api"
	"project/pkg/endpoint"
)

type MessagePush struct {
}

func (*MessagePush) Init(Router *endpoint.Scope) {
	url := Router.Group("message_push")
	{
		// 增
		url.POST("", api.Controllers.MessagePushApi.CreateMessagePush)
		//注销
		url.POST("/logout", api.Controllers.MessagePushApi.MessagePushMangeLogout)
	}
}
