package storage

import (
	"context"
	"encoding/json"
	"errors"
	"project/internal/brokerledger"
	"time"

	"gorm.io/gorm"
)

func (w *telemetryWriter) pipelineEnabled() bool {
	_, postgres := w.historyStore().(postgresHistoryStore)
	return w.brokerIngress && postgres && brokerledger.TelemetryPipelineEnabled() && w.db != nil && w.db.Config != nil && w.db.Dialector != nil && w.db.Dialector.Name() == "postgres"
}

// Group adjacent numeric fields only. Non-numeric batches retain the
// original representation. Never collapse timestamps or discard a field.
func encodeBatch(points []TelemetryData) ([]byte, error) {
	type sample struct {
		DeviceID, TenantID string
		TS                 int64
		Keys               []string
		Numbers            []float64
	}
	var groups []sample
	for _, p := range points {
		if p.NumberV == nil || p.BoolV != nil || p.StringV != nil {
			return json.Marshal(points)
		}
		i := len(groups) - 1
		if i < 0 || groups[i].DeviceID != p.DeviceID || groups[i].TS != p.TS || groups[i].TenantID != p.TenantID {
			groups = append(groups, sample{DeviceID: p.DeviceID, TenantID: p.TenantID, TS: p.TS})
			i++
		}
		groups[i].Keys = append(groups[i].Keys, p.Key)
		groups[i].Numbers = append(groups[i].Numbers, *p.NumberV)
	}
	if len(groups) == len(points) {
		return json.Marshal(points)
	}
	return json.Marshal(groups)
}

// The row is committed alongside the route-fenced receipt and automation intent.
// Never advance a stage separately from its projection.
func enqueuePoints(tx *gorm.DB, points []TelemetryData) error {
	data, err := encodeBatch(points)
	if err != nil {
		return err
	}
	return tx.Exec("INSERT INTO broker_telemetry_batches(points,point_count) VALUES (convert_to(?,'UTF8'),?)", string(data), len(points)).Error
}

// Decode the queued JSON in PostgreSQL without shipping full batches back
// and forth. A second statement sees AFTER triggers and concurrent winners
// from ON CONFLICT before advancing the durable checkpoint.
const claimBatchSQL = `WITH job AS MATERIALIZED (
 SELECT id,points,point_count FROM broker_telemetry_batches WHERE history_done=?
 ORDER BY id LIMIT 1 FOR UPDATE SKIP LOCKED
 )`
const batchKeysSQL = `, samples AS MATERIALIZED (
 SELECT "DeviceID" device_id,coalesce(field.name,"Key") key,"TS" ts FROM job
 CROSS JOIN LATERAL json_to_recordset(convert_from(job.points,'UTF8')::json)
 AS p("DeviceID" text,"Key" text,"TS" bigint,"Keys" text[]) LEFT JOIN LATERAL unnest(p."Keys") field(name) ON true
 )` + storedWinnersSQL

const insertBatchSQL = claimBatchSQL + `, inserted AS (
 INSERT INTO telemetry_datas(device_id,key,ts,bool_v,number_v,string_v,tenant_id)
 SELECT "DeviceID",coalesce(field.name,"Key"),"TS","BoolV",coalesce(field.val,"NumberV"),"StringV","TenantID"
 FROM job CROSS JOIN LATERAL json_to_recordset(convert_from(job.points,'UTF8')::json)
 AS p("DeviceID" text,"Key" text,"TS" bigint,"BoolV" boolean,"NumberV" double precision,"StringV" text,"TenantID" text,"Keys" text[],"Numbers" double precision[]) LEFT JOIN LATERAL unnest(p."Keys",p."Numbers") field(name,val) ON true
 ORDER BY 1,2,3 ON CONFLICT(device_id,key,ts) DO NOTHING`
const historyBatchSQL = insertBatchSQL + ` ) SELECT id,point_count FROM job`

// Only project RETURNING values for a complete, conflict-free batch. When
// another transaction won a key, leave projection to the committed reader.
const combinedBatchSQL = insertBatchSQL + `
 RETURNING device_id,key,ts,bool_v,number_v,string_v,tenant_id
 ), stored AS MATERIALIZED (
 SELECT * FROM inserted WHERE (SELECT count(*) FROM inserted)=(SELECT point_count FROM job)
 )` + pointLatestSQL + `, projected AS (` + pointUpsertSQL + `)
 SELECT id,point_count,(SELECT count(*) FROM inserted) AS inserted FROM job`
const latestBatchSQL = claimBatchSQL + batchKeysSQL + `, projected AS (` + pointUpsertSQL + `)
 SELECT id,point_count FROM job`
const checkedBatchSQL = `WITH job AS MATERIALIZED (
 SELECT points FROM broker_telemetry_batches WHERE id=?
 )` + batchKeysSQL
const checkCountsSQL = ` WHERE id=? AND point_count=(SELECT count(*) FROM samples)
 AND point_count=(SELECT count(*) FROM stored)`
const commitHistorySQL = checkedBatchSQL + ` UPDATE broker_telemetry_batches SET history_done=true` + checkCountsSQL
const commitLatestSQL = checkedBatchSQL + ` DELETE FROM broker_telemetry_batches` + checkCountsSQL + validLatestSQL

func projectPoints(db *gorm.DB, latest bool) (bool, error) { return projectBatch(db, latest, nil) }
func projectBatch(db *gorm.DB, latest bool, metrics *metricsCollector) (bool, error) {
	var job struct {
		ID int64

		PointCount int
	}
	err := db.Transaction(func(tx *gorm.DB) error {
		write, checkpoint := historyBatchSQL, commitHistorySQL
		if latest {
			write, checkpoint = latestBatchSQL, commitLatestSQL
		}
		result := tx.Raw(write, latest).Scan(&job)
		if result.Error != nil || result.RowsAffected == 0 {
			return result.Error
		}
		result = tx.Exec(checkpoint, job.ID, job.ID)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return errors.New("inconsistent telemetry batch or missing winner")
		}
		return nil
	})
	if err == nil && latest && job.ID != 0 && metrics != nil {
		metrics.addTelemetryWritten(int64(job.PointCount))
	}
	return job.ID != 0, err
}

func (w *telemetryWriter) projectCombined(db *gorm.DB) (bool, error) {
	var job struct {
		ID                   int64
		PointCount, Inserted int
	}
	err := db.Transaction(func(tx *gorm.DB) error {
		result := tx.Raw(combinedBatchSQL, false).Scan(&job)
		if result.Error != nil || result.RowsAffected == 0 {
			return result.Error
		}
		checkpoint := commitLatestSQL
		if job.Inserted != job.PointCount {
			checkpoint = commitHistorySQL
		}
		result = tx.Exec(checkpoint, job.ID, job.ID)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return errors.New("failed combined telemetry verification")
		}
		return nil
	})
	if err == nil && job.ID != 0 {
		if job.Inserted != job.PointCount {
			signalProjection(w.latestWake)
		} else if w.metrics != nil {
			w.metrics.addTelemetryWritten(int64(job.PointCount))
		}
	}
	return job.ID != 0, err
}

// Hints are coalesced. The database remains authoritative across processes and restarts.
func signalProjection(wake chan<- struct{}) {
	select {
	case wake <- struct{}{}:
	default:
	}
}

type projectionStep func(*gorm.DB) (bool, error)

// Rotate the first choice for fairness, probing each queue at most once per pass.
func alternateProjections(first, second projectionStep) projectionStep {
	return func(db *gorm.DB) (bool, error) {
		step := first
		first, second = second, first
		if found, err := step(db); found || err != nil {
			return found, err
		}
		return first(db)
	}
}

func (w *telemetryWriter) projectHistory(db *gorm.DB) (bool, error) {
	found, err := w.projectCombined(db)
	if err == nil || db.Statement.Context.Err() != nil {
		return found, err
	}
	// If the current table is unavailable, commit history independently.
	w.logger.Warnf("combined telemetry projection failed; trying history alone: %v", err)
	found, err = projectBatch(db, false, w.metrics)
	if found && err == nil {
		signalProjection(w.latestWake)
	}
	return found, err
}

func (w *telemetryWriter) consumePoints(ctx context.Context, latest bool) {
	wake, step := w.historyWake, w.projectHistory
	if latest {
		wake = w.latestWake
		step = func(db *gorm.DB) (bool, error) { return projectBatch(db, true, w.metrics) }
	} else if brokerledger.FanoutEnabled() {
		step = alternateProjections(func(db *gorm.DB) (bool, error) {
			return projectFanout(db, w.metrics)
		}, step)
	}
	w.runProjection(ctx, latest, wake, step)
}

func (w *telemetryWriter) runProjection(ctx context.Context, latest bool, wake <-chan struct{}, step projectionStep) {
	const minIdle, maxIdle = 25 * time.Millisecond, 2 * time.Second
	idle := minIdle
	for {
		select {
		case <-ctx.Done():
			return
		case <-w.stopCh:
			return
		default:
		}
		run, cancel := context.WithTimeout(ctx, 30*time.Second)
		found, err := step(w.db.WithContext(run))
		cancel()
		if found && err == nil {
			idle = minIdle
			continue
		}
		wait, hint := idle, wake
		if err != nil {
			w.logger.Warnf("telemetry projection latest=%t: %v", latest, err)
			wait, hint = time.Second, nil // New arrivals must not bypass the error retry delay.
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-w.stopCh:
			timer.Stop()
			return
		case <-hint:
			timer.Stop()
			idle = minIdle
		case <-timer.C:
			if err == nil {
				idle = min(2*idle, maxIdle)
			}
		}
	}
}
