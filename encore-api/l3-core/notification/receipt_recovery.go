package notification

import "context"

func (s *Store) ReconcileReceipts(ctx context.Context, limit int) (int, error) {
	return s.deliveryQueue().ReconcileReceipts(ctx, limit)
}
