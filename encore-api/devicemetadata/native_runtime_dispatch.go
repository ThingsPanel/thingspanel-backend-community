package devicemetadata

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"encore.app/internal/communityclient"
	"encore.dev/beta/errs"
	"encore.dev/cron"
	"encore.dev/rlog"
	"encore.dev/storage/sqldb"
)

// Outbox dispatcher (DM-RT-007). It pushes pending device_runtime_outbox rows
// to Community and records the result through recordRuntimeReceiptTx.
//
// Only kinds whose effect Community really implements are dispatched:
//
//	device_renumber  -> PUT /api/v1/device {device_number}
//	device_deletion  -> DELETE /api/v1/device/{id}
//	gateway_binding -> native gateway projection
//
// credential_change -> POST /api/v1/device/update/voucher (rotation and revocation
//                       both replace the device's voucher; see native_runtime_credential.go)
//
// administrative_state applies through the existing runtime owner and waits for
// active broker leases to be revoked. template_binding uses a frozen configuration acknowledged by the owner.

const runtimeDispatchEnv = "TP_RUNTIME_OUTBOX_DISPATCH"

// Keep selection and application capabilities in one list. Unsupported intents
// remain pending, but must not consume the bounded worker batch.
var runtimeDispatchKinds = [...]string{
	operationKindDeviceRenumber, operationKindDeviceDeletion,
	operationKindGatewayBinding, operationKindCredentialChange, operationKindAdministrativeState, operationKindTemplateBinding,
}

func supportsRuntimeDispatch(kind string) bool {
	for _, supported := range runtimeDispatchKinds {
		if kind == supported {
			return true
		}
	}
	return false
}

type runtimeOutboxItem struct {
	EventID    string
	TenantID   string
	DeviceID   string
	Kind       string
	Generation int64
	Desired    []byte
	Attempts   int
}

type runtimeApplyOutcome struct {
	// Skip means this applier cannot honestly apply the item; nothing is recorded.
	Skip        bool
	Applied     bool
	FailureCode string
	Retryable   bool
}

type runtimeApplier interface {
	Apply(ctx context.Context, item runtimeOutboxItem) runtimeApplyOutcome
}

type runtimeDispatchSummary struct {
	Applied, Failed, Skipped int
	recheckRevocation        bool
}

// dispatchRuntimeOutbox applies up to limit supported rows, least recently attempted first. A row
// is eligible when it is pending, or failed with an operation that is still
// pending (a retryable failure).
func dispatchRuntimeOutbox(ctx context.Context, applier runtimeApplier, limit int) (runtimeDispatchSummary, error) {
	var summary runtimeDispatchSummary
	rows, err := db.Query(ctx, `SELECT o.id::text,o.tenant_id::text,o.device_id::text,o.kind,o.generation,o.desired,o.attempts
		FROM device_runtime_outbox o
		JOIN metadata_operations m ON m.tenant_id=o.tenant_id AND m.id=o.operation_id
		WHERE o.state IN ('pending','failed') AND m.state='pending'
		AND o.kind IN ($2,$3,$4,$5,$6,$7)
		AND (o.kind <> 'template_binding' OR o.desired ? 'runtimeConfiguration')
		ORDER BY o.updated_at,o.created_at,o.id LIMIT $1`, limit,
		runtimeDispatchKinds[0], runtimeDispatchKinds[1], runtimeDispatchKinds[2], runtimeDispatchKinds[3], runtimeDispatchKinds[4], runtimeDispatchKinds[5])
	if err != nil {
		return summary, wrapDBErr(err, "list runtime outbox failed")
	}
	var items []runtimeOutboxItem
	for rows.Next() {
		var item runtimeOutboxItem
		if err := rows.Scan(&item.EventID, &item.TenantID, &item.DeviceID, &item.Kind, &item.Generation, &item.Desired, &item.Attempts); err != nil {
			rows.Close()
			return summary, wrapDBErr(err, "list runtime outbox failed")
		}
		items = append(items, item)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return summary, wrapDBErr(err, "list runtime outbox failed")
	}
	for _, item := range items {
		outcome := applier.Apply(ctx, item)
		if outcome.Skip {
			summary.Skipped++
			continue
		}
		digest, err := runtimeDesiredDigest(item.Desired)
		if err != nil {
			return summary, &errs.Error{Code: errs.Internal, Message: "failed to digest runtime event"}
		}
		receipt := runtimeReceipt{EventID: item.EventID, TenantID: item.TenantID, DeviceID: item.DeviceID,
			Generation: item.Generation, ContentDigest: digest, State: runtimeReceiptApplied, RequestID: "runtime-dispatch"}
		if !outcome.Applied {
			receipt.State, receipt.FailureCode, receipt.Retryable = runtimeReceiptFailed, outcome.FailureCode, outcome.Retryable
		}
		tx, err := db.Begin(ctx)
		if err != nil {
			return summary, wrapDBErr(err, "record runtime receipt failed")
		}
		if _, err := recordRuntimeReceiptTx(ctx, tx, receipt); err != nil {
			tx.Rollback()
			rlog.Error("runtime receipt rejected", "event_id", item.EventID, "error", err)
			continue
		}
		if err := tx.Commit(); err != nil {
			return summary, wrapDBErr(err, "record runtime receipt failed")
		}
		if outcome.Applied {
			summary.Applied++
		} else {
			summary.Failed++
			// An old lease may be awaiting its broker ACK. Recheck the same
			// durable event a few times, then fall back to periodic dispatch.
			if outcome.Retryable && item.Kind == operationKindCredentialChange && item.Attempts < 5 {
				var change credentialChangeDesired
				if json.Unmarshal(item.Desired, &change) == nil && change.Change == "revocation" {
					summary.recheckRevocation = true
				}
			}
		}
	}
	// Keep the queue order: a rotation may have been submitted just before
	// the revoke. One coalesced wake must not leave the latter a minute behind
	// a full batch. A stalled batch still waits for the periodic scan.
	if len(items) == limit && summary.Applied+summary.Failed > 0 && !summary.recheckRevocation {
		err = db.QueryRow(ctx, `SELECT EXISTS (
			SELECT 1 FROM device_runtime_outbox o
			JOIN metadata_operations m ON m.tenant_id=o.tenant_id AND m.id=o.operation_id
			WHERE o.state='pending' AND m.state='pending' AND o.kind=$1 AND o.desired->>'change'='revocation'
		)`, operationKindCredentialChange).Scan(&summary.recheckRevocation)
		if err != nil {
			return summary, wrapDBErr(err, "check pending credential revocations failed")
		}
	}
	return summary, nil
}

// communityRuntimeApplier maps outbox rows onto Community calls.
type communityRuntimeApplier struct {
	client *communityclient.Client
}

func (a communityRuntimeApplier) Apply(ctx context.Context, item runtimeOutboxItem) runtimeApplyOutcome {
	var desired map[string]any
	if err := json.Unmarshal(item.Desired, &desired); err != nil {
		return runtimeApplyOutcome{FailureCode: "DESIRED_INVALID"}
	}
	str := func(key string) string { s, _ := desired[key].(string); return s }
	if !supportsRuntimeDispatch(item.Kind) {
		return runtimeApplyOutcome{Skip: true}
	}
	if item.Kind == operationKindGatewayBinding {
		return applyRuntimeGateway(ctx, item)
	}
	legacyID, err := lookupRuntimeDeviceID(ctx, item.TenantID, item.DeviceID)
	if err != nil {
		if item.Kind == operationKindDeviceDeletion {
			completed, deletionErr := completeUnprovisionedDeviceDeletion(ctx, item)
			if deletionErr != nil {
				return runtimeApplyOutcome{FailureCode: "UNPROVISIONED_DELETION_UNCONFIRMED", Retryable: true}
			}
			if completed {
				return runtimeApplyOutcome{Applied: true}
			}
		}
		if item.Kind == operationKindCredentialChange {
			var change credentialChangeDesired
			if json.Unmarshal(item.Desired, &change) == nil && change.Change == "activation" {
				plan := planCredentialVoucher(ctx, item.TenantID, item.DeviceID, change)
				if plan.FailureCode != "" {
					return runtimeApplyOutcome{FailureCode: plan.FailureCode, Retryable: plan.Retryable}
				}
				if err := registerNativeMQTTRuntime(ctx, item, change, plan.Voucher); err == nil {
					return runtimeApplyOutcome{Applied: true}
				}
				return runtimeApplyOutcome{FailureCode: "RUNTIME_REGISTRATION_UNCONFIRMED", Retryable: true}
			}
		}
		return runtimeApplyOutcome{FailureCode: "RUNTIME_IDENTITY_UNKNOWN", Retryable: true}
	}
	if item.Kind == operationKindDeviceRenumber || item.Kind == operationKindDeviceDeletion || item.Kind == operationKindAdministrativeState || item.Kind == operationKindTemplateBinding {
		owned, ownershipErr := isOwnedNativeRuntime(ctx, item.TenantID, item.DeviceID)
		if ownershipErr != nil {
			return runtimeApplyOutcome{FailureCode: "RUNTIME_OWNERSHIP_UNAVAILABLE", Retryable: true}
		}
		if !owned && (item.Kind == operationKindAdministrativeState || item.Kind == operationKindTemplateBinding) {
			return runtimeApplyOutcome{FailureCode: "RUNTIME_NOT_OWNED"}
		}
		if owned {
			if err := applyNativeRuntimeLifecycle(ctx, item, str("deviceNumber")); err != nil {
				if errors.Is(err, communityclient.ErrRejected) {
					return runtimeApplyOutcome{FailureCode: "RUNTIME_LIFECYCLE_REJECTED"}
				}
				return runtimeApplyOutcome{FailureCode: "RUNTIME_LIFECYCLE_UNCONFIRMED", Retryable: true}
			}
			return runtimeApplyOutcome{Applied: true}
		}
	}
	switch item.Kind {
	case operationKindDeviceRenumber:
		err = a.client.SetDeviceNumber(ctx, legacyID, str("deviceNumber"))
	case operationKindDeviceDeletion:
		err = a.client.RemoveDevice(ctx, legacyID)
		if errors.Is(err, communityclient.ErrRejected) {
			// A previous pass may have deleted the device before its receipt was
			// recorded; a repeat is then refused. Count that as applied only if
			// Community confirms the device no longer exists.
			if gone, goneErr := a.client.DeviceGone(ctx, legacyID); goneErr == nil && gone {
				err = nil
			}
		}
	case operationKindCredentialChange:
		var change credentialChangeDesired
		if json.Unmarshal(item.Desired, &change) != nil {
			return runtimeApplyOutcome{FailureCode: "DESIRED_INVALID"}
		}
		if change.Change == "revocation" {
			// The native owner fences the exact credential ID and creates its
			// own disabled voucher. It never needs another credential's secret.
			if result, handled := applyOwnerCredential(ctx, item, change, unusableVoucher()); handled {
				return result
			}
		}
		plan := planCredentialVoucher(ctx, item.TenantID, item.DeviceID, change)
		if plan.FailureCode != "" {
			return runtimeApplyOutcome{FailureCode: plan.FailureCode, Retryable: plan.Retryable}
		}
		if change.Change != "revocation" {
			if result, handled := applyOwnerCredential(ctx, item, change, plan.Voucher); handled {
				return result
			}
		}
		err = a.client.SetDeviceVoucher(ctx, legacyID, plan.Voucher)

	}
	if err == nil {
		return runtimeApplyOutcome{Applied: true}
	}
	if errors.Is(err, communityclient.ErrRejected) {
		return runtimeApplyOutcome{FailureCode: "RUNTIME_REJECTED"}
	}
	return runtimeApplyOutcome{FailureCode: "RUNTIME_UNAVAILABLE", Retryable: true}
}

// lookupRuntimeDeviceID reads the Community identity straight from the access
// binding so it also works for devices already soft-deleted.
func lookupRuntimeDeviceID(ctx context.Context, tenantID, deviceID string) (string, error) {
	var namespace, externalID sql.NullString
	err := db.QueryRow(ctx, `SELECT runtime_namespace,runtime_external_id FROM device_access_bindings
		WHERE tenant_id=$1 AND device_id=$2`, tenantID, deviceID).Scan(&namespace, &externalID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) && !errors.Is(err, sqldb.ErrNoRows) {
		return "", wrapDBErr(err, "read runtime identity failed")
	}
	var ref *RuntimeRef
	if namespace.Valid && externalID.Valid {
		ref = &RuntimeRef{Namespace: namespace.String, ExternalID: externalID.String}
	}
	return resolveRuntimeDeviceID(ref, deviceID)
}

var _ = cron.NewJob("dispatch-device-runtime-outbox", cron.JobConfig{
	Title:    "Apply pending device changes to the Community runtime",
	Every:    1 * cron.Minute,
	Endpoint: DispatchDeviceRuntimeOutbox,
})

var revocationRetryScheduled atomic.Bool

// DispatchDeviceRuntimeOutbox is private operational work. It does nothing
// unless TP_RUNTIME_OUTBOX_DISPATCH=on, so an environment without a reachable
// Community runtime keeps its operations truthfully pending.
//
//encore:api private
func DispatchDeviceRuntimeOutbox(ctx context.Context) error {
	if strings.TrimSpace(os.Getenv(runtimeDispatchEnv)) != "on" {
		return nil
	}
	summary, err := dispatchRuntimeOutbox(ctx, communityRuntimeApplier{client: nativeRuntimeClient()}, 50)
	if err != nil {
		return err
	}
	if summary.Applied+summary.Failed > 0 {
		rlog.Info("device runtime outbox dispatched", "applied", summary.Applied, "failed", summary.Failed, "skipped", summary.Skipped)
	}
	if summary.recheckRevocation {
		scheduleRevocationRetry()
	}
	return nil
}

func scheduleRevocationRetry() {
	if strings.TrimSpace(os.Getenv(backgroundWorkersEnv)) != "on" || !revocationRetryScheduled.CompareAndSwap(false, true) {
		return
	}
	time.AfterFunc(2*time.Second, func() {
		revocationRetryScheduled.Store(false)
		wakeRuntimeOutbox()
	})
}

// An identity-mode lookup supplies a read ID, never proof of ownership.
// Initial registration rechecks the complete binding under the device lock.
func applyOwnerCredential(ctx context.Context, item runtimeOutboxItem, change credentialChangeDesired, voucher string) (runtimeApplyOutcome, bool) {
	owned, err := isOwnedNativeRuntime(ctx, item.TenantID, item.DeviceID)
	if err != nil {
		return runtimeApplyOutcome{FailureCode: "RUNTIME_OWNERSHIP_UNAVAILABLE", Retryable: true}, true
	}
	if !owned {
		if os.Getenv("TP_RUNTIME_OWNER_URL") == "" && os.Getenv("TP_AUTOMATION_MODE") != "native" {
			return runtimeApplyOutcome{}, false
		}
		if change.Change != "activation" {
			return runtimeApplyOutcome{FailureCode: "RUNTIME_NOT_OWNED"}, true
		}
	}
	if err := registerNativeMQTTRuntime(ctx, item, change, voucher); err != nil {
		return runtimeApplyOutcome{FailureCode: "RUNTIME_REGISTRATION_UNCONFIRMED", Retryable: true}, true
	}
	return runtimeApplyOutcome{Applied: true}, true
}
