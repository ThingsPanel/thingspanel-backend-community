package service

import (
	"context"
	"encoding/json"
	"gorm.io/gorm"
	"project/internal/automationbridge"
	"project/internal/brokerledger"
	"project/internal/model"
	"time"
)

// ProcessNativeAutomationBatch claims a contiguous prefix of direct telemetry.
// Delegations, business events and expired leases retain single-event fencing.
func ProcessNativeAutomationBatch(ctx context.Context, db *gorm.DB, cell string, client *automationbridge.Client) (bool, error) {
	type row struct {
		ID, DeviceID, TenantID, SourceDevice, Phase, BrokerCell, Enabled string
		RouteEpoch, SourceEpoch                                          uint64
		CreatedAt                                                        time.Time
		Payload                                                          []byte
		ReceiptValues                                                    []byte
		Attempts                                                         int
	}
	limit := 256
	if brokerledger.TelemetryPipelineEnabled() {
		limit = 768
	}
	var batch []automationbridge.Uplink
	var ids []string
	var lease time.Time
	var fallback, fenced bool
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var rows []row
		// Keep binding lock order identical to the writer. Never hold locks during delivery.
		err := tx.Raw(`WITH candidates AS MATERIALIZED (
 SELECT e.id,e.tenant_id,e.device_id,e.updated_at,e.created_at,r.device_id AS source_device,r.route_epoch AS source_epoch,
 CASE WHEN r.stream='telemetry_sample' AND r.device_id=e.device_id AND e.payload->>'receipt_values'='true' THEN r.payload END AS receipt_values
 FROM broker_ingress_effects e JOIN broker_ingress_receipts r ON r.id=e.receipt_id AND r.tenant_id=e.tenant_id
 WHERE e.state IN ('pending','dispatching') AND e.effect_kind='automation' AND e.retry_after<=now() AND r.broker_cell=?
 ORDER BY e.updated_at,e.created_at,e.id LIMIT ?
 ), locked AS MATERIALIZED (
 SELECT b.* FROM broker_transport_bindings b JOIN (SELECT DISTINCT tenant_id,source_device FROM candidates) c
 ON b.tenant_id=c.tenant_id AND b.device_id=c.source_device
 ORDER BY b.tenant_id,b.device_id FOR SHARE OF b
 )
 SELECT c.receipt_values,c.id,c.tenant_id,c.device_id,c.source_device,c.source_epoch,b.phase,b.broker_cell,b.route_epoch,
 d.is_enabled AS enabled,e.created_at,e.payload,e.attempts
 FROM candidates c JOIN broker_ingress_effects e ON e.id=c.id
 LEFT JOIN locked b ON b.device_id=c.source_device AND b.tenant_id=c.tenant_id
 LEFT JOIN devices d ON d.id=c.device_id AND d.tenant_id=c.tenant_id
 WHERE e.state IN ('pending','dispatching') AND e.retry_after<=now()
 ORDER BY c.updated_at,c.created_at,c.id FOR UPDATE OF e SKIP LOCKED`, cell, limit).Scan(&rows).Error
		if err != nil || len(rows) == 0 {
			return err
		}
		// These rows and their route bindings are already locked. Resolve an
		// expired direct prefix without starving live work behind it. Keep the
		// established execution window and audit reason, never acknowledge delivery.
		var expired []string
		now := time.Now()
		for _, r := range rows {
			if r.TenantID != rows[0].TenantID || r.SourceDevice != r.DeviceID ||
				r.Phase != "active" || r.BrokerCell != cell || r.RouteEpoch != r.SourceEpoch ||
				!r.CreatedAt.Before(now.Add(-2*time.Minute)) || r.Attempts != 0 {
				break
			}
			var payload struct {
				Delegation json.RawMessage `json:"delegated_route"`
			}
			if json.Unmarshal(r.Payload, &payload) != nil || len(payload.Delegation) > 0 {
				break
			}
			expired = append(expired, r.ID)
		}
		if len(expired) > 0 {
			fenced = true
			return tx.Exec("UPDATE broker_ingress_effects SET state='fenced',last_error='automation trigger outside execution window',updated_at=now() WHERE id IN ?", expired).Error
		}
		size := 0
		for _, r := range rows {
			var t struct {
				Type        string          `json:"trigger_param_type"`
				Cell        string          `json:"broker_cell"`
				Epoch       uint64          `json:"route_epoch"`
				Delegation  json.RawMessage `json:"delegated_route"`
				Values      json.RawMessage `json:"trigger_values"`
				FromReceipt bool            `json:"receipt_values"`
			}
			if json.Unmarshal(r.Payload, &t) != nil {
				break
			}
			if t.FromReceipt {
				if t.Type != model.TRIGGER_PARAM_TYPE_TEL || len(t.Values) != 0 || !json.Valid(r.ReceiptValues) {
					break
				}
				t.Values = r.ReceiptValues
			}
			if r.TenantID != rows[0].TenantID || r.SourceDevice != r.DeviceID || r.Phase != "active" || r.Enabled != "enabled" || r.BrokerCell != cell || r.RouteEpoch != r.SourceEpoch || time.Since(r.CreatedAt) > 2*time.Minute || time.Until(r.CreatedAt) > 5*time.Second || len(t.Delegation) > 0 || (t.Type != model.TRIGGER_PARAM_TYPE_TEL && t.Type != model.TRIGGER_PARAM_TYPE_STATUS) || t.Cell != cell || t.Epoch != r.RouteEpoch || len(t.Values) == 0 || t.Values[0] != '{' || r.Attempts != 0 {
				break
			}
			e := automationbridge.Uplink{TenantID: r.TenantID, DeviceID: r.DeviceID, MessageID: r.ID, ObservedAt: r.CreatedAt.UTC().Format(time.RFC3339Nano), Class: "telemetry", Values: string(t.Values), Source: "community-durable-ingress"}
			if t.Type == model.TRIGGER_PARAM_TYPE_STATUS {
				e.Class = "status"
			}
			data, _ := json.Marshal(e)
			size += len(data) + 1
			if size >= 1<<20 {
				break
			}
			batch = append(batch, e)
			ids = append(ids, r.ID)
		}
		if len(ids) == 0 {
			fallback = true
			return nil
		}
		lease = time.Now().UTC().Truncate(time.Microsecond).Add(30 * time.Second)
		return tx.Exec("UPDATE broker_ingress_effects SET state='dispatching',attempts=attempts+1,retry_after=?,updated_at=now() WHERE id IN ?", lease, ids).Error
	})
	if err != nil {
		return false, err
	}
	if fenced {
		return true, nil
	}
	if fallback {
		return ProcessBrokerNativeAutomationEffect(ctx, db, cell, client.Deliver)
	}
	if len(batch) == 0 {
		return false, nil
	}
	err = client.DeliverTelemetry(ctx, batch)
	state, detail := "completed", ""
	if err != nil {
		state, detail = "pending", err.Error()
	}
	finish := db.WithContext(ctx).Exec("UPDATE broker_ingress_effects SET state=?,last_error=?,retry_after=now()+interval '1 second',updated_at=now() WHERE id IN ? AND state='dispatching' AND retry_after=? AND attempts=1", state, detail, ids, lease)
	if finish.Error != nil {
		return true, finish.Error
	}
	return true, err
}
