package notification

import (
	"github.com/ThingsPanel/thingspanel-common-components/pkg/alarmnotification/delivery"
)

type JitteredRetryPolicy = delivery.JitteredRetryPolicy

func NewJitteredRetryPolicy() JitteredRetryPolicy { return delivery.NewJitteredRetryPolicy() }
