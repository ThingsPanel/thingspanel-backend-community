package dal

import (
	"context"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"project/pkg/global"
	"time"
)

type alarmNotificationTrace struct {
	Deployment string `gorm:"column:source_deployment_id" json:"deploymentId"`
	Event      string `gorm:"column:source_event_id" json:"eventId"`
	Action     string `gorm:"column:source_action_id" json:"actionId"`
	Policy     string `gorm:"column:notification_group_id" json:"policyId"`
	Revision   int64  `gorm:"column:group_revision" json:"revision"`
	State      string `gorm:"column:state" json:"outboxState"`
}

func attachAlarmNotifications(tenant string, list []map[string]interface{}) {
	if tenant == "" || len(list) == 0 || global.DB == nil {
		return
	}
	ids := make([]string, 0, len(list))
	for _, row := range list {
		if id, ok := row["id"].(string); ok && id != "" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var traces []alarmNotificationTrace
	err := global.DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Model(&SourceOutboxRecord{}).Select("source_deployment_id,source_event_id,source_action_id,notification_group_id,group_revision,state").Where("tenant_id=? AND source_event_id IN ?", tenant, ids).Order("occurred_at,source_action_id").Scan(&traces).Error
	if err != nil {
		return
	}
	byEvent := map[string][]alarmNotificationTrace{}
	for _, t := range traces {
		byEvent[t.Event] = append(byEvent[t.Event], t)
	}
	for _, row := range list {
		if id, ok := row["id"].(string); ok && len(byEvent[id]) > 0 {
			row["notificationTrace"] = byEvent[id]
		}
	}
}
