package notification

import (
	"context"
	"database/sql"

	"github.com/ThingsPanel/thingspanel-common-components/pkg/alarmnotification/delivery"
)

type idempotencyRecord = delivery.IdempotencyRecord

func idempotencyStore() delivery.Idempotency {
	return delivery.Idempotency{
		Classify:    classifyStoreError,
		Invalid:     func() error { return storeErr(StoreErrorInvalid) },
		Conflict:    func() error { return storeErr(StoreErrorConflict) },
		Unavailable: func() error { return storeErr(StoreErrorUnavailable) },
	}
}
func validIdempotencyInput(tenantID, operation, key, digest string) bool {
	return delivery.ValidIdempotencyInput(tenantID, operation, key, digest)
}

func findIdempotencyTx(ctx context.Context, tx *sql.Tx, tenantID, operation, key string) (*idempotencyRecord, error) {
	return idempotencyStore().FindTx(ctx, tx, tenantID, operation, key)
}

func beginIdempotencyTx(ctx context.Context, tx *sql.Tx, tenantID, operation, key, digest, resourceType, resourceID string, version int64) (*idempotencyRecord, bool, error) {
	return idempotencyStore().BeginTx(ctx, tx, tenantID, operation, key, digest, resourceType, resourceID, version)
}
