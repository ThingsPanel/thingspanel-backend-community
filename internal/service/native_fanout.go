package service

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"project/internal/automationbridge"
	"project/internal/model"
)

// One ordered reader per broker cell. The transaction owns only an advisory
// lock during HTTP delivery. A crash retries the same deterministic event IDs.
func ProcessFanout(ctx context.Context, db *gorm.DB, cell string, deliver func(context.Context, []automationbridge.Uplink) error) (bool, error) {
	var job struct {
		ID int64
		N  int
	}
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var locked bool
		if err := tx.Raw("SELECT pg_try_advisory_xact_lock(hashtext('fanout-automation'),hashtext(?))", cell).Scan(&locked).Error; err != nil || !locked {
			return err
		}
		q := tx.Raw("SELECT id,cardinality(receipt_ids) n FROM broker_telemetry_fanout WHERE broker_cell=? AND automation_at IS NULL ORDER BY id LIMIT 1", cell).Scan(&job)
		if q.Error != nil || q.RowsAffected == 0 {
			return q.Error
		}
		var rows []struct {
			ID, TenantID, DeviceID string
			RouteEpoch             uint64
			CreatedAt              time.Time
			Payload                []byte
			Active                 bool
		}
		if err := tx.Raw(`SELECT r.id,r.tenant_id,r.device_id,r.route_epoch,r.created_at,r.payload,
 coalesce(b.route_epoch=r.route_epoch AND b.phase='active' AND b.broker_cell=r.broker_cell AND d.is_enabled='enabled',false) active
 FROM broker_telemetry_fanout j CROSS JOIN LATERAL unnest(j.receipt_ids) WITH ORDINALITY u(id,pos)
 JOIN broker_ingress_receipts r ON r.id=u.id AND r.tenant_id=j.tenant_id AND r.broker_cell=j.broker_cell AND r.stream='telemetry_sample'
 LEFT JOIN broker_transport_bindings b ON b.tenant_id=r.tenant_id AND b.device_id=r.device_id
 LEFT JOIN devices d ON d.tenant_id=r.tenant_id AND d.id=r.device_id
 WHERE j.id=? ORDER BY u.pos`, job.ID).Scan(&rows).Error; err != nil {
			return err
		}
		if len(rows) != job.N {
			return errors.New("incomplete fanout receipts")
		}
		batch := make([]automationbridge.Uplink, 0, len(rows))
		now := time.Now()
		for _, r := range rows {
			id := uuid.NewSHA1(uuid.NameSpaceOID, []byte(r.ID+"/"+r.DeviceID+"/automation")).String()
			if !r.Active || now.Sub(r.CreatedAt) > 2*time.Minute || r.CreatedAt.Sub(now) > 5*time.Second {
				// Preserve a terminal record with an explicit reason rather than reporting delivery.
				reason := "automation trigger outside execution window"
				if !r.Active {
					reason = "inactive or changed telemetry route"
				}
				if e := tx.Exec(`INSERT INTO broker_ingress_effects(id,receipt_id,tenant_id,device_id,effect_kind,payload,created_at,state,last_error)
 VALUES(?,?,?,?,'automation',jsonb_build_object('receipt_values',true,'broker_cell',?::text,'route_epoch',?::bigint,'trigger_param_type',?::text),?,'fenced',?)`, id, r.ID, r.TenantID, r.DeviceID, cell, r.RouteEpoch, model.TRIGGER_PARAM_TYPE_TEL, r.CreatedAt, reason).Error; e != nil {
					return e
				}
				continue
			}
			batch = append(batch, automationbridge.Uplink{TenantID: r.TenantID, DeviceID: r.DeviceID, MessageID: id, ObservedAt: r.CreatedAt.UTC().Format(time.RFC3339Nano), Class: "telemetry", Values: string(r.Payload), Source: "community-durable-ingress"})
		}
		if len(batch) > 0 {
			if e := deliver(ctx, batch); e != nil {
				return e
			}
		}
		q = tx.Exec("UPDATE broker_telemetry_fanout SET automation_at=clock_timestamp(),fenced=? WHERE id=? AND automation_at IS NULL", len(rows)-len(batch), job.ID)
		if q.Error != nil {
			return q.Error
		}
		if q.RowsAffected != 1 {
			return errors.New("fanout checkpoint conflict")
		}
		return nil
	})
	return job.ID != 0, err
}
