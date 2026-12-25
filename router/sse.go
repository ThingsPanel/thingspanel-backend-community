package router

import (
	sseapi "project/internal/api/sseapi"

	"project/pkg/endpoint"
)

func SSERouter(Router *endpoint.Scope) {
	var sseApi sseapi.SSEApi
	sa := Router.Group("events")
	{
		sa.GET("", sseApi.HandleSystemEvents)

	}
}
