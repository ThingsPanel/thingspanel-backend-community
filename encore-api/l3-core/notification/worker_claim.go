package notification

import (
	"context"
	"database/sql"
	delivery "github.com/ThingsPanel/thingspanel-common-components/pkg/alarmnotification/delivery"
	"github.com/google/uuid"
	"time"
)

func (s *Store) deliveryQueue() *delivery.Queue {
	return &delivery.Queue{
		Database: s.database, Now: s.now, Invalid: func() error { return storeErr(StoreErrorInvalid) }, Classify: classifyStoreError,

		Retry: s.retry, NewConflictID: uuid.NewString, ClearReceiptSchedule: true,
		Conflict:   func() error { return storeErr(StoreErrorConflict) },
		NotFound:   func() error { return storeErr(StoreErrorNotFound) },
		StaleClaim: func() error { return storeErr(StoreErrorStaleClaim) },
		SealReceipt: func(ctx context.Context, p delivery.ReceiptPrincipal, eventID string, raw []byte) (delivery.SealedReceipt, error) {
			snapshot, err := s.seal(ctx, SnapshotAAD{ScopeKind: "tenant", TenantID: p.TenantID, ResourceID: p.InstanceID, Version: 1, Purpose: "receipt-event", Slot: eventID}, raw)
			return delivery.SealedReceipt{KeyRef: snapshot.KeyRef, Ciphertext: snapshot.Ciphertext, AADVersion: snapshot.AADVersion}, err
		},
		ClaimOne: func(ctx context.Context, tx *sql.Tx, c delivery.Candidate, now time.Time, lease time.Duration) (DeliveryClaim, error) {
			return s.claimOneTx(ctx, tx, claimCandidate{tenantID: c.TenantID, deliveryID: c.DeliveryID, instanceID: c.InstanceID, configVersion: c.ConfigVersion, expiresAt: c.ExpiresAt}, now, lease)
		},
	}
}
func (s *Store) ClaimDeliveriesFair(ctx context.Context, limit int, leaseFor time.Duration, afterTenant string) ([]DeliveryClaim, string, error) {
	return s.deliveryQueue().ClaimDeliveriesFair(ctx, limit, leaseFor, afterTenant)
}
func (s *Store) RecoverExpiredClaimsBounded(ctx context.Context, now time.Time, limit int) (int, error) {
	return s.deliveryQueue().RecoverExpiredClaimsBounded(ctx, now, limit)
}
