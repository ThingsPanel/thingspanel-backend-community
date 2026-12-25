package api

import (
	"net/http"
	"project/internal/model"
	"project/internal/service"
	"project/pkg/utils"

	"project/pkg/endpoint"
)

type MessagePushApi struct {
}

// /api/v1/message_push [post]
func (*MessagePushApi) CreateMessagePush(c *endpoint.Call) {
	var req model.CreateMessagePushReq
	if !BindAndValidate(c, &req) {
		return
	}
	var userClaims = c.MustGet("claims").(*utils.UserClaims)
	device, err := service.GroupApp.MessagePush.BindDevice(c.Request.Context(), &req, userClaims, c.GetHeader("x-token"))
	if err != nil {
		c.AbortWithStatusJSON(http.StatusBadRequest, map[string]any{"code": 400, "message": "App device registration rejected"})
		return
	}
	c.Set("data", map[string]any{"bindingId": device.ID, "userId": device.UserID, "tenantId": device.TenantID})
}

// /api/v1/message_push/logout [post]
func (*MessagePushApi) MessagePushMangeLogout(c *endpoint.Call) {
	var req model.MessagePushMangeLogoutReq
	if !BindAndValidate(c, &req) {
		return
	}
	var userClaims = c.MustGet("claims").(*utils.UserClaims)
	if err := service.GroupApp.MessagePush.UnbindDevice(c.Request.Context(), userClaims.ID, req.PushId, c.GetHeader("x-token")); err != nil {
		c.Error(err)
		return
	}
	c.Set("data", nil)
}
