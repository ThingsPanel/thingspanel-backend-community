package model

type CreateMessagePushReq struct {
	AppID          string `json:"appId"`
	InstallationID string `json:"installationId"`
	PushId         string `json:"pushId" validate:"required"`
	DeviceType     string `json:"deviceType" validate:"required"`
}

type MessagePushMangeLogoutReq struct {
	PushId string `json:"pushId" validate:"required"`
}
