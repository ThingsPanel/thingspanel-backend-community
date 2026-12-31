package storage

import (
	frameid "github.com/ThingsPanel/thingspanel-common-components/pkg/telemetry"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
	"project/internal/algorithm"
	"project/internal/brokerdelegate"
	"project/internal/brokerledger"
	"project/internal/brokerroute"
	"project/internal/diagnostics"
	"project/internal/model"
	"project/internal/northbound"
)

type telemetryCommitUnknown struct{ err error }

func (e *telemetryCommitUnknown) Error() string {
	return "telemetry transaction outcome unknown: " + e.err.Error()
}
func (e *telemetryCommitUnknown) Unwrap() error { return e.err }

var errEffectCapacity = errors.New("trusted telemetry automation capacity exceeded")
var errTelemetryRouteFenced = errors.New("trusted telemetry route is fenced")

type telemetryEffectBudget struct {
	Count int64
	Bytes int64
}

type telemetryBinding struct {
	TenantID, DeviceID, BrokerCell, Phase string
	RouteEpoch                            uint64
}

// doFlushTrusted keeps batching while making the final SQL write and its
// automation intent atomic with the authoritative transport route. Only a successful commit
// releases the optional direct telemetry ACK.
func (w *telemetryWriter) doFlushTrusted(batch []*telemetryBatchItem) {
	accepted, written, failed, err := w.commitTrustedTelemetry(batch)
	// Capacity errors have already rolled back. Give the consumer time to
	// drain without turning a full batch into hundreds of competing transactions.
	for delay := 50 * time.Millisecond; errors.Is(err, errEffectCapacity) && delay <= time.Second; delay *= 2 {
		select {
		case <-w.stopCh:
			delay = 2 * time.Second
		case <-time.After(delay):
			accepted, written, failed, err = w.commitTrustedTelemetry(batch)
		}
	}
	var unknown *telemetryCommitUnknown
	if errors.As(err, &unknown) {
		finishTrustedDeliveries(batch, nil, err)
		for _, item := range batch {
			if item != nil {
				w.debug.Record(item.deviceID, "uplink", "telemetry_storage", "storage_outcome_unknown")
			}
		}
		w.metrics.addTelemetryFailed(int64(failed))
		w.metrics.addTelemetryUnknown(int64(telemetryPointCount(batch) - failed))
		w.metrics.recordTelemetryBatch(telemetryPointCount(batch))
		w.logger.Warnf("trusted telemetry outcome unknown; no fallback: %v", err)
		return
	}
	if err != nil && len(batch) > 1 {
		// Best-effort fallback retains the SAME fencing transaction per item.
		// Never fall through to the legacy writer after a trusted batch error.
		mid := len(batch) / 2
		w.doFlushTrusted(batch[:mid])
		w.doFlushTrusted(batch[mid:])
		return
	}
	finishTrustedDeliveries(batch, accepted, err)
	if err != nil {
		for _, item := range batch {
			if item != nil {
				w.debug.Record(item.deviceID, "uplink", "telemetry_storage", "storage_failed")
				diagnostics.GetInstance().RecordStorageFailedPoints(item.deviceID, len(item.points), "telemetry write failed")
			}
		}
		w.logger.Warnf("trusted telemetry batch failed; no successful commit: %v", err)
	}
	w.metrics.addTelemetryWritten(int64(written))
	w.metrics.addTelemetryFailed(int64(failed))
	w.metrics.recordTelemetryBatch(written + failed)
	if err == nil {
		if failed > 0 && (w.debug != nil || diagnostics.GetInstance().IsEnabled()) {
			acceptedItems := make(map[*telemetryBatchItem]struct{}, len(accepted))
			for _, item := range accepted {
				acceptedItems[item] = struct{}{}
			}
			for _, item := range batch {
				if item == nil {
					continue
				}
				if _, ok := acceptedItems[item]; !ok {
					w.debug.Record(item.deviceID, "uplink", "telemetry_storage", "storage_failed")
					diagnostics.GetInstance().RecordStorageFailedPoints(item.deviceID, len(item.points), "telemetry write failed")
				}
			}
		}
		for _, item := range accepted {
			w.debug.Record(item.deviceID, "uplink", "telemetry_storage", "storage_confirmed")
			if item.afterCommit != nil {
				item.afterCommit()
			}
		}
	}
}
func (w *telemetryWriter) commitTrustedTelemetry(batch []*telemetryBatchItem) (accepted []*telemetryBatchItem, written, failed int, err error) {
	if len(batch) == 0 {
		return
	}
	if w.db == nil {
		return nil, 0, telemetryPointCount(batch), errors.New("trusted telemetry database unavailable")
	}
	duplicatesCommitted := 0
	var queuedDirect bool
	// A large batch includes route lock wait, history, current values and
	// durable effects. A deadline during COMMIT cannot be safely retried.
	timeout := 5 * time.Second
	if len(batch) > 1 {
		timeout = 25 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	tx := w.db.Session(&gorm.Session{Logger: logger.Default.LogMode(logger.Silent)}).WithContext(ctx).Begin(&sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if tx.Error != nil {
		return nil, 0, telemetryPointCount(batch), tx.Error
	}
	defer tx.Rollback()
	var frames frameid.FrameBatch
	err = func(tx *gorm.DB) error {
		// Use the same tenant admission lock as ingress before sorted binding locks.
		tenants := map[string]bool{}
		type bindingKey struct{ tenant, transport string }
		bindings := map[bindingKey]*telemetryBatchItem{}
		for _, item := range batch {
			if validTrustedTelemetry(item) != nil {
				if item != nil {
					failed += len(item.points)
				}
				continue
			}
			tenants[item.tenantID] = true
			bindings[bindingKey{item.tenantID, item.route.TransportDeviceID}] = item
			if item.route.Delegation != nil {
				bindings[bindingKey{item.tenantID, item.route.Delegation.TargetDeviceID}] = item
			}

		}
		names := make([]string, 0, len(tenants))
		for id := range tenants {
			names = append(names, id)
		}
		direct := len(batch) > 1 && len(names) == 1
		seen := map[string]bool{}
		for _, it := range batch {
			if validTrustedTelemetry(it) != nil || it.route.Delegation != nil || it.deviceID != it.route.TransportDeviceID || seen[it.route.ReceiptID] {
				direct = false
				break
			}
			seen[it.route.ReceiptID] = true
		}
		// Keep migrations, delegated writes and other effect producers exclusive.
		// Direct writers may share admission with connection observations. Serialize
		// their budget check separately. Queued writers check before row locks.
		admission := "SELECT pg_advisory_xact_lock(hashtext(?))"
		if direct {
			admission = "SELECT pg_advisory_xact_lock_shared(hashtext(?))"
		}
		sort.Strings(names)
		for _, id := range names {
			if e := tx.Exec(admission, id).Error; e != nil {
				return e
			}
		}
		queuedDirect = direct && w.pipelineEnabled()
		budgets := map[string]*telemetryEffectBudget{}
		loadBudget := func(tenant string) error {
			budget := &telemetryEffectBudget{}
			if e := tx.Table("broker_ingress_effects").Select("count(*) AS count,coalesce(sum(octet_length(payload::text)),0) AS bytes").Where("tenant_id=? AND state='pending'", tenant).Scan(budget).Error; e != nil {
				return e
			}
			if queuedDirect && brokerledger.FanoutEnabled() {
				var usage telemetryEffectBudget
				if e := tx.Raw(`SELECT coalesce(sum(cardinality(receipt_ids)),0) count,coalesce(sum(payload_bytes),0) bytes FROM broker_telemetry_fanout WHERE tenant_id=? AND (automation_at IS NULL OR history_at IS NULL)`, tenant).Scan(&usage).Error; e != nil {
					return e
				}
				budget.Count += usage.Count
				budget.Bytes += usage.Bytes
			}
			budgets[tenant] = budget
			return nil
		}
		const lockBudget = "SELECT pg_advisory_xact_lock(hashtext('telemetry-budget'),hashtext(?))"
		if queuedDirect {
			if e := tx.Exec(lockBudget, names[0]).Error; e != nil {
				return e
			}
			if e := loadBudget(names[0]); e != nil {
				return e
			}
			if e := checkDirectSlots(tx, batch, budgets[names[0]]); e != nil {
				return e
			}
		}
		keys := make([]bindingKey, 0, len(bindings))
		for key := range bindings {
			keys = append(keys, key)
		}
		sort.Slice(keys, func(i, j int) bool {
			if keys[i].tenant != keys[j].tenant {
				return keys[i].tenant < keys[j].tenant
			}
			return keys[i].transport < keys[j].transport
		})
		current := map[bindingKey]telemetryBinding{}
		connectionOnly := map[string]bool{}
		for start := 0; start < len(keys); {
			end := start
			var ids []string
			for end < len(keys) && keys[end].tenant == keys[start].tenant {
				ids = append(ids, keys[end].transport)
				end++
			}
			if direct {
				// Drain the sorted binding locks before acquiring any device
				// locks. MATERIALIZED alone permits lazy consumption, so the
				// uncorrelated count is a one-time gate on the device query.
				var rows []struct {
					DeviceID, BrokerCell, Phase string
					RouteEpoch                  uint64
					ConnectionOnly              bool
				}
				if err := tx.Raw(`WITH locked AS MATERIALIZED (
 SELECT tenant_id,device_id,broker_cell,phase,route_epoch
 FROM broker_transport_bindings WHERE tenant_id=? AND device_id IN ?
 ORDER BY device_id FOR SHARE
 )
 SELECT b.device_id,b.broker_cell,b.phase,b.route_epoch,
 coalesce(d.device_config_id,'')='' AS connection_only
 FROM locked b JOIN devices d ON d.tenant_id=b.tenant_id AND d.id=b.device_id
 WHERE (SELECT count(*) FROM locked)>0 AND d.is_enabled='enabled' AND coalesce(d.parent_id,'')=''
 ORDER BY d.id FOR SHARE OF d`, keys[start].tenant, ids).Scan(&rows).Error; err != nil {
					return err
				}
				for _, r := range rows {
					current[bindingKey{keys[start].tenant, r.DeviceID}] = telemetryBinding{TenantID: keys[start].tenant, DeviceID: r.DeviceID, BrokerCell: r.BrokerCell, Phase: r.Phase, RouteEpoch: r.RouteEpoch}
					connectionOnly[r.DeviceID] = r.ConnectionOnly
				}
			} else {
				var locked []telemetryBinding
				if err := tx.Table("broker_transport_bindings").Clauses(clause.Locking{Strength: "UPDATE"}).Where("tenant_id=? AND device_id IN ?", keys[start].tenant, ids).Order("device_id").Find(&locked).Error; err != nil {
					return err
				}
				for _, r := range locked {
					current[bindingKey{r.TenantID, r.DeviceID}] = r
				}
			}
			start = end
		}
		for _, item := range batch {
			if validTrustedTelemetry(item) != nil {
				continue
			}
			r := item.route
			b, ok := current[bindingKey{item.tenantID, r.TransportDeviceID}]
			if !ok || b.Phase != "active" || b.BrokerCell != r.BrokerCell || b.RouteEpoch != r.RouteEpoch {
				failed += len(item.points)
				continue
			}
			if r.Delegation != nil {
				e := brokerdelegate.Lock(tx, item.tenantID, r.Delegation, false)
				if errors.Is(e, brokerroute.ErrFenced) || errors.Is(e, brokerroute.ErrConnecting) {
					failed += len(item.points)
					continue
				}
				if e != nil {
					return e
				}
			}
			if !direct {
				if e := validateTelemetryAncestry(tx, item); errors.Is(e, errTelemetryRouteFenced) {
					failed += len(item.points)
					continue
				} else if e != nil {
					return e
				}
			}
			if frame := item.route.Frame; frame != nil {
				raw, ok := tx.Statement.ConnPool.(*sql.Tx)
				if !ok {
					return errors.New("gateway receipt needs the history transaction")
				}
				r := item.route
				pending, err := frames.Pending(ctx, raw, frame, item.tenantID, r.TransportDeviceID, item.deviceID, r.BrokerCell, r.RouteEpoch, r.ReceiptID)
				if err != nil {
					return err
				}
				if !pending {
					continue
				}
			}
			accepted = append(accepted, item)
		}
		if len(accepted) == 0 {
			return nil
		}
		history, _, duplicates := w.deduplicateAndConvert(accepted)
		asyncPoints := queuedDirect && len(history) > 0
		if len(history) > 0 && !asyncPoints {
			var e error
			written, e = w.historyStore().AppendInTx(tx, history)
			if e != nil {
				return e
			}
		}

		if direct && !queuedDirect {
			if e := tx.Exec(lockBudget, names[0]).Error; e != nil {
				return e
			}
		}
		for _, item := range accepted {
			if budgets[item.tenantID] == nil {
				if e := loadBudget(item.tenantID); e != nil {
					return e
				}
			}
			budget := budgets[item.tenantID]
			if direct {
				duplicatesCommitted = duplicates
				if !asyncPoints {
					history = nil
				}
				return w.recordDirect(ctx, tx, accepted, budget, connectionOnly, history)
			}
			if e := w.recordTrustedTelemetry(ctx, tx, item, budget); e != nil {
				return e
			}
		}
		duplicatesCommitted = duplicates
		return nil
	}(tx)
	if err != nil {
		if rollbackErr := tx.Rollback().Error; rollbackErr != nil {
			return nil, 0, failed, &telemetryCommitUnknown{err: fmt.Errorf("write failed; rollback outcome unknown: %w", rollbackErr)}
		}
		return nil, 0, telemetryPointCount(batch), err
	}
	if err = tx.Commit().Error; err != nil {
		return nil, 0, failed, &telemetryCommitUnknown{err: err}
	}
	if queuedDirect && len(accepted) > 0 {
		signalProjection(w.historyWake)
	}
	if duplicatesCommitted > 0 {
		w.metrics.addTelemetryDuplicates(int64(duplicatesCommitted))
	}
	return
}
func validTrustedTelemetry(item *telemetryBatchItem) error {
	if item == nil || item.route == nil || item.tenantID == "" || item.deviceID == "" || len(item.points) > 4096 {
		return errTelemetryRouteFenced
	}
	r := item.route
	if r.Delegation != nil && (r.Delegation.Validate() != nil || r.Delegation.TransportDeviceID != r.TransportDeviceID || r.Delegation.TransportRouteEpoch != r.RouteEpoch || r.Delegation.BrokerCell != r.BrokerCell || r.Delegation.ObservedAt.UnixMilli() != r.ObservedAt.UnixMilli()) {
		return errTelemetryRouteFenced
	}
	if _, err := uuid.Parse(r.ReceiptID); err != nil {
		return errTelemetryRouteFenced
	}
	if r.TransportDeviceID == "" || r.BrokerCell == "" || r.RouteEpoch == 0 || r.ObservedAt.IsZero() || r.ObservedAt.UnixMilli() != item.timestamp || r.ObservedAt.After(time.Now().Add(5*time.Second)) {
		return errTelemetryRouteFenced
	}
	return nil
}
func telemetryPointCount(items []*telemetryBatchItem) int {
	n := 0
	for _, item := range items {
		if item != nil {
			n += len(item.points)
		}
	}
	return n
}
func validateTelemetryAncestry(tx *gorm.DB, item *telemetryBatchItem) error {
	id := item.deviceID
	visited := map[string]bool{}
	for depth := 0; depth < 8; depth++ {
		if visited[id] {
			return errTelemetryRouteFenced
		}
		visited[id] = true
		var device model.Device
		e := tx.Clauses(clause.Locking{Strength: "SHARE"}).Where("id=? AND tenant_id=? AND is_enabled='enabled'", id, item.tenantID).Take(&device).Error
		if errors.Is(e, gorm.ErrRecordNotFound) {
			return errTelemetryRouteFenced
		}
		if e != nil {
			return e
		}
		if id == item.route.TransportDeviceID {
			if item.route.Delegation != nil && !visited[item.route.Delegation.TargetDeviceID] {
				return errTelemetryRouteFenced
			}
			if device.ParentID != nil && *device.ParentID != "" {
				return errTelemetryRouteFenced
			}
			return nil
		}
		if device.ParentID == nil || *device.ParentID == "" {
			return errTelemetryRouteFenced
		}
		id = *device.ParentID
	}
	return errTelemetryRouteFenced
}
func (w *telemetryWriter) recordTrustedTelemetry(ctx context.Context, tx *gorm.DB, item *telemetryBatchItem, budget *telemetryEffectBudget) error {
	values := map[string]interface{}{}
	for _, p := range item.points {
		if _, exists := values[p.Key]; exists {
			return errors.New("duplicate trusted telemetry point key")
		}
		values[p.Key] = p.Value
	}
	payload, e := json.Marshal(values)
	if e != nil {
		return e
	}
	if len(payload) > 1<<20 {
		return errors.New("trusted telemetry sample exceeds payload limit")
	}
	r := item.route
	digest := sha256.Sum256(payload)
	metadata := map[string]interface{}{"source": "trusted_telemetry_batch", "timestamp": item.timestamp, "logical_device_id": item.deviceID}
	if r.Delegation != nil {
		metadata["delegated_route"] = r.Delegation
	}
	meta, e := json.Marshal(metadata)
	if e != nil {
		return e
	}
	// A stable platform receipt is created at the actual batch acceptance boundary,
	// not at the earlier best-effort MQTT/bus acknowledgement.
	q := tx.Exec(`INSERT INTO broker_ingress_receipts(id,tenant_id,device_id,stream,broker_cell,route_epoch,payload,metadata,canonical_sha256,state,created_at,processed_at) VALUES(?,?,?,'telemetry_sample',?,?,?,?::jsonb,?,'processed',?,now()) ON CONFLICT(id) DO NOTHING`, r.ReceiptID, item.tenantID, r.TransportDeviceID, r.BrokerCell, r.RouteEpoch, payload, string(meta), digest[:], r.ObservedAt)
	if q.Error != nil {
		return q.Error
	}
	if q.RowsAffected == 0 {
		var count int64
		if e := tx.Table("broker_ingress_receipts").Where("id=? AND tenant_id=? AND device_id=? AND broker_cell=? AND route_epoch=? AND canonical_sha256=? AND stream='telemetry_sample' AND metadata->>'logical_device_id'=?", r.ReceiptID, item.tenantID, r.TransportDeviceID, r.BrokerCell, r.RouteEpoch, digest[:], item.deviceID).Count(&count).Error; e != nil {
			return e
		}
		if count != 1 {
			return errors.New("trusted telemetry receipt conflicts")
		}
		// Original admission committed the batch or its fallback effect atomically.
		// Replaying this receipt must never create a second, per-message task.
		var candidate bool
		if err := tx.Raw("SELECT coalesce(metadata->>'fanout_candidate','false')='true' FROM broker_ingress_receipts WHERE id=?", r.ReceiptID).Scan(&candidate).Error; err != nil {
			return err
		}
		if candidate {
			return nil
		}
	}
	// Keep receipt digests based on the original input. Retries must never
	// advance a window twice or overwrite the original automation intent.
	if q.RowsAffected > 0 {
		derived, err := algorithm.Process(tx, item.tenantID, item.deviceID, values)
		if err != nil {
			w.logger.Warnf("Algorithm evaluation skipped: %v", err)
		}
		if len(derived) > 0 {
			extra := &telemetryBatchItem{tenantID: item.tenantID, deviceID: item.deviceID, timestamp: item.timestamp}
			for k, v := range derived {
				extra.points = append(extra.points, TelemetryDataPoint{Key: k, Value: v})
				values[k] = v
			}
			history, _, _ := w.deduplicateAndConvert([]*telemetryBatchItem{extra})
			if _, err := w.historyStore().AppendInTx(tx, history); err != nil {
				return err
			}
		}
	}
	intentData := map[string]interface{}{"trigger_param_type": model.TRIGGER_PARAM_TYPE_TEL, "trigger_values": values, "route_epoch": r.RouteEpoch, "broker_cell": r.BrokerCell}
	if r.Delegation != nil {
		intentData["delegated_route"] = r.Delegation
	}
	intent, e := json.Marshal(intentData)
	if e != nil {
		return e
	}
	id := uuid.NewSHA1(uuid.NameSpaceOID, []byte(r.ReceiptID+"/"+item.deviceID+"/automation")).String()
	var size struct{ Bytes int64 }
	inserted := tx.Raw(`INSERT INTO broker_ingress_effects(id,receipt_id,tenant_id,device_id,effect_kind,payload,created_at) VALUES(?,?,?,?,'automation',?::jsonb,?) ON CONFLICT(receipt_id,device_id,effect_kind) DO NOTHING RETURNING octet_length(payload::text) AS bytes`, id, r.ReceiptID, item.tenantID, item.deviceID, string(intent), r.ObservedAt).Scan(&size)
	if inserted.Error != nil {
		return inserted.Error
	}
	if inserted.RowsAffected > 0 {
		budget.Count++
		budget.Bytes += size.Bytes
	}
	if budget.Count > brokerledger.MaxPendingEffects || budget.Bytes > brokerledger.MaxPendingEffectBytes {
		return errEffectCapacity
	}

	proofBytes, e := json.Marshal(r.Delegation)
	if e != nil {
		return e
	}
	delegatedJSON := string(proofBytes)
	if e := tx.Exec(`INSERT INTO broker_telemetry_activity(tenant_id,device_id,transport_device_id,broker_cell,route_epoch,receipt_id,observed_at,next_check_at,delegated_route) VALUES(?,?,?,?,?,?,?,now(),?::jsonb) ON CONFLICT(tenant_id,device_id) DO UPDATE SET transport_device_id=excluded.transport_device_id,broker_cell=excluded.broker_cell,route_epoch=excluded.route_epoch,receipt_id=excluded.receipt_id,observed_at=excluded.observed_at,next_check_at=now(),delegated_route=excluded.delegated_route WHERE broker_telemetry_activity.route_epoch<>excluded.route_epoch OR broker_telemetry_activity.broker_cell<>excluded.broker_cell OR broker_telemetry_activity.transport_device_id<>excluded.transport_device_id OR broker_telemetry_activity.observed_at<=excluded.observed_at`, item.tenantID, item.deviceID, r.TransportDeviceID, r.BrokerCell, r.RouteEpoch, r.ReceiptID, r.ObservedAt, delegatedJSON).Error; e != nil {
		return e
	}
	// Northbound enrolment shares this transaction: if the row cannot be
	// written, the telemetry batch must not commit either. Capacity rejection is
	// recorded separately and is not an error.
	if e := northbound.EnrollTelemetry(ctx, tx, northbound.TelemetryInput{
		TenantID:   item.tenantID,
		DeviceID:   item.deviceID,
		ReceiptID:  r.ReceiptID,
		OccurredAt: r.ObservedAt,
		Values:     values,
	}); e != nil {
		return e
	}
	return tx.Exec(`INSERT INTO broker_state_projection_queue(tenant_id,device_id) VALUES(?,?) ON CONFLICT(tenant_id,device_id) DO NOTHING`, item.tenantID, item.deviceID).Error
}
