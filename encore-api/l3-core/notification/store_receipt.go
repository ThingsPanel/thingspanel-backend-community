package notification

import (
	"context"
	"encore.app/l3-core/notification/contract"
	delivery "github.com/ThingsPanel/thingspanel-common-components/pkg/alarmnotification/delivery"
)

func (s *Store) FinishDelivery(ctx context.Context, finish DeliveryFinish) error {
	return s.deliveryQueue().FinishDelivery(ctx, finish)
}
func (s *Store) AcceptReceipt(ctx context.Context, principal ReceiptPrincipal, event contract.PluginReceiptV1, digest string) (contract.ReceiptAck, error) {
	ack, err := s.deliveryQueue().AcceptReceipt(ctx, delivery.ReceiptPrincipal(principal), event, digest)
	return contract.ReceiptAck{Accepted: ack.Accepted}, err
}
func safeProviderCode(code string) string { return delivery.SafeProviderCode(code) }
