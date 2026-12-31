package notification

import (
	"context"
	"time"
)

func (s *Store) ExpireQueued(ctx context.Context, now time.Time, limit int) (int, error) {
	return s.deliveryQueue().ExpireQueued(ctx, now, limit)
}
