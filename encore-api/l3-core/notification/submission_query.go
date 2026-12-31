package notification

import (
	"context"
	"encore.app/l3-core/notification/contract"
	"github.com/ThingsPanel/thingspanel-common-components/pkg/alarmnotification/delivery"
)

type NotificationListFilter = delivery.NotificationListFilter

func (s *Store) notifications() delivery.Notifications[contract.NotificationView] {
	return delivery.Notifications[contract.NotificationView]{Idempotency: idempotencyStore(), Database: s.database, GetNotification: s.GetNotification}
}
func (s *Store) ListNotifications(ctx context.Context, tenant string, filter NotificationListFilter) (contract.NotificationListData, error) {
	return s.notifications().ListNotifications(ctx, tenant, filter)
}
