package storage

import (
	"encoding/json"
	"errors"

	"gorm.io/gorm"
)

type pointSet struct {
	data, keys string
	count      int
}

const pointLatestSQL = `, latest AS (
 SELECT DISTINCT ON(device_id,key) device_id,key,to_timestamp(ts/1000.0) ts,bool_v,number_v,string_v,tenant_id
 FROM stored ORDER BY device_id,key,stored.ts DESC)`
const pointUpsertSQL = `
 INSERT INTO telemetry_current_datas(device_id,key,ts,bool_v,number_v,string_v,tenant_id)
 SELECT * FROM latest ORDER BY device_id,key
 ON CONFLICT(device_id,key) DO UPDATE SET ts=excluded.ts,bool_v=excluded.bool_v,number_v=excluded.number_v,string_v=excluded.string_v,tenant_id=excluded.tenant_id
 WHERE telemetry_current_datas.ts<=excluded.ts`
const pointHistoryInsertSQL = ` INSERT INTO telemetry_datas(device_id,key,ts,bool_v,number_v,string_v,tenant_id)
 SELECT x->>'DeviceID',x->>'Key',(x->>'TS')::bigint,
 (x->>'BoolV')::boolean,(x->>'NumberV')::double precision,x->>'StringV',x->>'TenantID'
 FROM jsonb_array_elements(?::jsonb) x ORDER BY 1,2,3 ON CONFLICT(device_id,key,ts) DO NOTHING
`
const pointWinnersSQL = `WITH samples AS MATERIALIZED (
 SELECT x->>0 device_id,x->>1 key,(x->>2)::bigint ts FROM jsonb_array_elements(?::jsonb) x
 )` + storedWinnersSQL
const storedWinnersSQL = `, stored AS MATERIALIZED (
 SELECT h.* FROM samples s JOIN telemetry_datas h USING(device_id,key,ts)
 WHERE h.ts BETWEEN (SELECT min(ts) FROM samples) AND (SELECT max(ts) FROM samples)
 )` + pointLatestSQL

// RETURNING feeds the current snapshot directly for an all-new batch. A
// conflict requires a new READ COMMITTED snapshot to see a concurrent winner.
// In both cases verify persisted values after all row triggers have fired.
func writePointSet(tx *gorm.DB, body *pointSet) (int, error) {
	var inserted int
	err := tx.Raw(`WITH fresh AS (
`+pointHistoryInsertSQL+` RETURNING device_id,key,ts,bool_v,number_v,string_v,tenant_id
 ), stored AS (
 SELECT * FROM fresh WHERE (SELECT count(*) FROM fresh)=?
 )`+pointLatestSQL+`, projected AS (`+pointUpsertSQL+`) SELECT count(*) FROM fresh`, body.data, body.count).Scan(&inserted).Error
	if err != nil {
		return 0, err
	}
	if inserted != body.count {
		if err := tx.Exec(pointWinnersSQL+pointUpsertSQL, body.keys).Error; err != nil {
			return 0, err
		}
	}
	if err := verifyLatest(tx, body); err != nil {
		return 0, err
	}
	return inserted, nil
}

func verifyLatest(tx *gorm.DB, body *pointSet) error {
	var valid bool
	err := tx.Raw(pointWinnersSQL+`
 SELECT (SELECT count(*) FROM stored)=(SELECT count(*) FROM samples)
`+validLatestSQL, body.keys).Scan(&valid).Error
	if err != nil {
		return err
	}
	if !valid {
		return errors.New("inconsistent telemetry history or current winner")
	}
	return nil
}

const validLatestSQL = ` AND NOT EXISTS (SELECT 1 FROM latest l LEFT JOIN telemetry_current_datas c USING(device_id,key)
 WHERE c.device_id IS NULL OR c.tenant_id IS DISTINCT FROM l.tenant_id OR c.ts IS NULL OR c.ts<l.ts OR
 (c.ts=l.ts AND ROW(c.bool_v,c.number_v,c.string_v) IS DISTINCT FROM ROW(l.bool_v,l.number_v,l.string_v)))`

func pointSetPayload(points []TelemetryData) *pointSet {
	if len(points) < 64 {
		return nil
	}
	return pointSetPayloadAll(points)
}

func pointSetPayloadAll(points []TelemetryData) *pointSet {
	data, err := json.Marshal(points)
	if err != nil {
		return nil
	}
	keys := make([][3]any, len(points))
	for i, p := range points {
		keys[i] = [3]any{p.DeviceID, p.Key, p.TS}
	}
	encoded, err := json.Marshal(keys)
	if err != nil {
		return nil
	}
	return &pointSet{data: string(data), keys: string(encoded), count: len(points)}
}
