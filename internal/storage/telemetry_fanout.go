package storage

import (
	"errors"
	"gorm.io/gorm"
)

// Readers never lock the shared progress row during projection or delivery.
// A stage advances only in the same transaction as the verified projection.
const fanoutSamples = `WITH samples AS MATERIALIZED (
 SELECT r.device_id, p.key,(r.metadata->>'timestamp')::bigint ts,p.value::double precision number_v,r.tenant_id
 FROM broker_telemetry_fanout b CROSS JOIN LATERAL unnest(b.receipt_ids) u(id)
 JOIN broker_ingress_receipts r ON r.id=u.id AND r.tenant_id=b.tenant_id AND r.broker_cell=b.broker_cell
 CROSS JOIN LATERAL json_each_text(convert_from(r.payload,'UTF8')::json) p
 WHERE b.id=? AND r.stream='telemetry_sample'
 )`

func projectFanout(db *gorm.DB, metrics *metricsCollector) (bool, error) {
	var job struct {
		ID         int64
		PointCount int
	}
	err := db.Transaction(func(tx *gorm.DB) error {
		q := tx.Raw(`WITH candidates AS MATERIALIZED (
 SELECT id,point_count FROM broker_telemetry_fanout WHERE history_at IS NULL ORDER BY id LIMIT 4)
 SELECT id,point_count FROM candidates
 WHERE pg_try_advisory_xact_lock(hashtext('fanout-history'),hashtext(id::text)) LIMIT 1`).Scan(&job)
		if q.Error != nil || q.RowsAffected == 0 {
			return q.Error
		}
		var n int
		if e := tx.Raw(fanoutSamples+`, inserted AS (
 INSERT INTO telemetry_datas(device_id,key,ts,number_v,tenant_id)
 SELECT device_id,key,ts,number_v,tenant_id FROM samples ORDER BY 1,2,3
 ON CONFLICT(device_id,key,ts) DO NOTHING RETURNING device_id,key,ts,bool_v,number_v,string_v,tenant_id
 ), stored AS (SELECT * FROM inserted WHERE (SELECT count(*) FROM inserted)=?)
 `+pointLatestSQL+`, projected AS (`+pointUpsertSQL+`) SELECT count(*) FROM inserted`, job.ID, job.PointCount).Scan(&n).Error; e != nil {
			return e
		}
		if n != job.PointCount {
			if e := tx.Exec(fanoutSamples+storedWinnersSQL+pointUpsertSQL, job.ID).Error; e != nil {
				return e
			}
		}
		q = tx.Exec(fanoutSamples+storedWinnersSQL+` UPDATE broker_telemetry_fanout SET history_at=clock_timestamp()
 WHERE id=? AND history_at IS NULL AND point_count=(SELECT count(*) FROM stored)`+validLatestSQL, job.ID, job.ID)
		if q.Error != nil {
			return q.Error
		}
		if q.RowsAffected != 1 {
			return errors.New("incomplete fanout history projection")
		}
		return nil
	})
	if err == nil && job.ID != 0 && metrics != nil {
		metrics.addTelemetryWritten(int64(job.PointCount))
	}
	return job.ID != 0, err
}
