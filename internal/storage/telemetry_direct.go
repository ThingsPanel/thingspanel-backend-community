package storage

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"project/internal/algorithm"
	"project/internal/brokerledger"
	"project/internal/model"
	"project/internal/northbound"
)

// Direct batches contain non-delegated devices. Replays and gateways
// use the original per-record path so their conflict and ancestry checks survive.
type directRow struct {
	ID, Effect, Tenant, Device, Cell string
	ConnectionOnly                   bool `json:",omitempty"`
	Epoch                            uint64
	Observed                         time.Time
	Payload, Digest                  []byte          `json:",omitempty"`
	Metadata, Intent                 json.RawMessage `json:",omitempty"`
}

func (w *telemetryWriter) recordDirect(ctx context.Context, tx *gorm.DB, batch []*telemetryBatchItem, budget *telemetryEffectBudget, connectionOnly map[string]bool, queued []TelemetryData) error {
	asyncPoints := len(queued) > 0
	shared := asyncPoints && brokerledger.FanoutEnabled() && len(batch) <= 768
	total, size := 0, 0
	for _, p := range queued {
		if p.NumberV == nil {
			shared = false
			break
		}
	}
	rows := make([]directRow, len(batch))
	values := make([]map[string]any, len(batch))
	for i, item := range batch {
		r := item.route
		v := map[string]any{}
		for _, p := range item.points {
			if _, ok := v[p.Key]; ok {
				return errors.New("duplicate trusted telemetry point key")
			}
			v[p.Key] = p.Value
		}
		body, err := json.Marshal(v)
		if err != nil {
			return err
		}
		if len(body) > 1<<20 {
			return errors.New("trusted telemetry sample exceeds payload limit")
		}
		total += len(item.points)
		size += len(body)
		if r.BrokerCell != batch[0].route.BrokerCell {
			shared = false
		}
		digest := sha256.Sum256(body)
		meta, err := json.Marshal(map[string]any{"source": "trusted_telemetry_batch", "timestamp": item.timestamp, "logical_device_id": item.deviceID, "fanout_candidate": shared})
		if err != nil {
			return err
		}
		rows[i] = directRow{ID: r.ReceiptID, Effect: uuid.NewSHA1(uuid.NameSpaceOID, []byte(r.ReceiptID+"/"+item.deviceID+"/automation")).String(), Tenant: item.tenantID, Device: item.deviceID, Cell: r.BrokerCell, Epoch: r.RouteEpoch, Observed: r.ObservedAt, Payload: body, Digest: digest[:], Metadata: meta}
		values[i] = v
	}
	b, err := json.Marshal(rows)
	if err != nil {
		return err
	}
	var fresh []string
	if err = tx.Raw(`INSERT INTO broker_ingress_receipts(id,tenant_id,device_id,stream,broker_cell,route_epoch,payload,metadata,canonical_sha256,state,created_at,processed_at)
 SELECT (x->>'ID')::uuid,x->>'Tenant',x->>'Device','telemetry_sample',x->>'Cell',(x->>'Epoch')::bigint,decode(x->>'Payload','base64'),x->'Metadata',decode(x->>'Digest','base64'),'processed',(x->>'Observed')::timestamptz,now()
 FROM jsonb_array_elements(?::jsonb) x ON CONFLICT(id) DO NOTHING RETURNING id::text`, string(b)).Scan(&fresh).Error; err != nil {
		return err
	}
	inserted := make(map[string]bool, len(fresh))
	for _, id := range fresh {
		inserted[id] = true
	}
	shared = shared && total == len(queued) && len(fresh) == len(batch) && size <= 256*1024
	enroll := northbound.TelemetryBatch(ctx, tx)
	for i, r := range rows {
		if !inserted[r.ID] {
			// The single-item path checks the digest and logical device before accepting a replay.
			if err = w.recordTrustedTelemetry(ctx, tx, batch[i], budget); err != nil {
				return err
			}
			continue
		}
		v := values[i]
		derived, e := algorithm.Process(tx, r.Tenant, r.Device, v)
		if e != nil {
			w.logger.Warnf("Algorithm evaluation skipped: %v", e)
		}
		if len(derived) > 0 {
			shared = false
			extra := &telemetryBatchItem{tenantID: r.Tenant, deviceID: r.Device, timestamp: batch[i].timestamp}
			for k, val := range derived {
				extra.points = append(extra.points, TelemetryDataPoint{Key: k, Value: val})
				v[k] = val
			}
			history, _, _ := w.deduplicateAndConvert([]*telemetryBatchItem{extra})
			if _, err = w.historyStore().AppendInTx(tx, history); err != nil {
				return err
			}
		}
		// The receipt is immutable and protected by the effect foreign key.
		// Derived values do not live there and must remain inline.
		intent := map[string]any{"trigger_param_type": model.TRIGGER_PARAM_TYPE_TEL, "broker_cell": r.Cell, "route_epoch": r.Epoch}
		if asyncPoints && len(derived) == 0 {
			intent["receipt_values"] = true
		} else {
			intent["trigger_values"] = v
		}
		rows[i].Intent, err = json.Marshal(intent)
		if err != nil {
			return err
		}
		rows[i].ConnectionOnly = connectionOnly[r.Device]
		rows[i].Metadata = nil
		rows[i].Payload = nil
		rows[i].Digest = nil
		if err = enroll(northbound.TelemetryInput{TenantID: r.Tenant, DeviceID: r.Device, ReceiptID: r.ID, OccurredAt: r.Observed, Values: v}); err != nil {
			return err
		}
	}
	if shared && budget.Bytes+int64(size) > brokerledger.MaxPendingEffectBytes {
		return errEffectCapacity
	}
	if shared {
		ids := make([]string, len(rows))
		for i := range rows {
			ids[i] = rows[i].ID
		}
		data, e := json.Marshal(ids)
		if e != nil {
			return e
		}
		if e = tx.Exec(`INSERT INTO broker_telemetry_fanout(tenant_id,broker_cell,receipt_ids,point_count,payload_bytes)
 VALUES(?,?,ARRAY(SELECT value::uuid FROM jsonb_array_elements_text(?::jsonb)),?,?)`, rows[0].Tenant, rows[0].Cell, string(data), total, size).Error; e != nil {
			return e
		}
	}
	b, err = json.Marshal(rows)
	if err != nil {
		return err
	}
	// Without a device configuration only socket observations determine status.
	// Preserve the scheduled recheck for an unchanged direct route. New, moved
	// and heartbeat-configured devices must still be projected immediately.
	var delta telemetryEffectBudget
	err = tx.Raw(`WITH batch AS MATERIALIZED (
 SELECT (x->>'ID')::uuid receipt,(x->>'Effect')::uuid effect,x->>'Tenant' tenant,x->>'Device' device,x->>'Cell' cell,(x->>'Epoch')::bigint epoch,(x->>'Observed')::timestamptz observed,x->'Intent' intent,coalesce((x->>'ConnectionOnly')::boolean,false) connection_only
 FROM jsonb_array_elements(?::jsonb) x WHERE x->>'Intent' IS NOT NULL
 ), effects AS (
 INSERT INTO broker_ingress_effects(id,receipt_id,tenant_id,device_id,effect_kind,payload,created_at)
 SELECT effect,receipt,tenant,device,'automation',intent,observed FROM batch WHERE NOT ? RETURNING octet_length(payload::text) bytes
 ), activity AS (
 INSERT INTO broker_telemetry_activity(tenant_id,device_id,transport_device_id,broker_cell,route_epoch,receipt_id,observed_at,next_check_at,delegated_route)
 SELECT DISTINCT ON(tenant,device) tenant,device,device,cell,epoch,receipt,observed,now(),'null'::jsonb FROM batch ORDER BY tenant,device,observed DESC,receipt DESC
 ON CONFLICT(tenant_id,device_id) DO UPDATE SET transport_device_id=excluded.transport_device_id,broker_cell=excluded.broker_cell,route_epoch=excluded.route_epoch,receipt_id=excluded.receipt_id,observed_at=excluded.observed_at,next_check_at=CASE WHEN broker_telemetry_activity.route_epoch=excluded.route_epoch AND broker_telemetry_activity.broker_cell=excluded.broker_cell
 AND broker_telemetry_activity.transport_device_id=excluded.transport_device_id AND excluded.device_id IN (SELECT device FROM batch WHERE connection_only)
 THEN broker_telemetry_activity.next_check_at ELSE now() END,delegated_route=excluded.delegated_route
 WHERE broker_telemetry_activity.route_epoch<>excluded.route_epoch OR broker_telemetry_activity.broker_cell<>excluded.broker_cell OR broker_telemetry_activity.transport_device_id<>excluded.transport_device_id OR broker_telemetry_activity.observed_at<=excluded.observed_at
 RETURNING tenant_id,device_id,next_check_at
 ), projection AS (
 INSERT INTO broker_state_projection_queue(tenant_id,device_id) SELECT tenant_id,device_id FROM activity WHERE next_check_at<=now() ORDER BY tenant_id,device_id
 ON CONFLICT(tenant_id,device_id) DO NOTHING
 )
 SELECT count(*) count,coalesce(sum(bytes),0) bytes FROM effects`, string(b), shared).Scan(&delta).Error
	if err != nil {
		return err
	}
	if budget.Count+delta.Count > brokerledger.MaxPendingEffects || budget.Bytes+delta.Bytes > brokerledger.MaxPendingEffectBytes {
		return errEffectCapacity
	}
	if asyncPoints && !shared && len(inserted) > 0 {
		// Common case: conversion and deduplication already ran before admission.
		if len(inserted) == len(batch) {
			return enqueuePoints(tx, queued)
		}
		freshBatch := make([]*telemetryBatchItem, 0, len(inserted))
		for _, item := range batch {
			if inserted[item.route.ReceiptID] {
				freshBatch = append(freshBatch, item)
			}
		}
		points, _, _ := w.deduplicateAndConvert(freshBatch)
		if len(points) > 0 {
			return enqueuePoints(tx, points)
		}
	}
	return nil
}

func checkDirectSlots(tx *gorm.DB, batch []*telemetryBatchItem, budget *telemetryEffectBudget) error {
	// Avoid writing a large batch only to roll it back when the consumer
	// is behind. Replays do not consume new effect slots.
	if budget.Count+int64(len(batch)) > brokerledger.MaxPendingEffects {
		ids := make([]string, len(batch))
		for i, item := range batch {
			ids[i] = item.route.ReceiptID
		}
		var existing int64
		if err := tx.Table("broker_ingress_receipts").Where("id IN ?", ids).Count(&existing).Error; err != nil {
			return err
		}
		if budget.Count+int64(len(batch))-existing > brokerledger.MaxPendingEffects {
			return errEffectCapacity
		}
	}
	return nil
}
