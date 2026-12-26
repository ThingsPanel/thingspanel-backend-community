package devicemetadata

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"time"

	"encore.dev/beta/errs"
	"github.com/jackc/pgx/v5"
)

type CalcPoint struct {
	EventTime string  `json:"eventTime"`
	Value     float64 `json:"value"`
}
type CalcResult struct {
	Definition    CalcDefinition `json:"definition"`
	Value         *float64       `json:"value"`
	Quality       string         `json:"quality"`
	Reason        string         `json:"reason"`
	Inputs        []*float64     `json:"inputs"`
	EventTime     string         `json:"eventTime,omitempty"`
	History       []CalcPoint    `json:"history,omitempty"`
	HistoryReason string         `json:"historyReason,omitempty"`
}

type calcSource struct{ kind, key string }
type calcSample struct {
	value *float64
	at    time.Time
}
type calcSnapshot map[calcSource]calcSample

func calcEvaluate(d CalcDefinition, values []*float64) CalcResult {
	result := CalcResult{Definition: d, Inputs: values, Quality: "WAITING", Reason: "等待输入数据"}
	node, err := compileCalculation(d)
	if err != nil || len(values) != len(d.Inputs) {
		result.Quality, result.Reason = "ERROR", "计算定义无效"
		return result
	}
	for i, v := range values {
		if v == nil {
			result.Reason = "等待 " + d.Inputs[i].Identifier + " 的数值"
			return result
		}
	}
	value, reason := node.evaluate(values)
	if reason != "" {
		result.Quality, result.Reason = "ERROR", reason
		return result
	}
	result.Quality, result.Reason, result.Value = "GOOD", "", &value
	return result
}

func calcCurrent(d CalcDefinition, snapshot calcSnapshot, now time.Time) CalcResult {
	values := make([]*float64, len(d.Inputs))
	var latest time.Time
	var stale, invalid string
	for i, input := range d.Inputs {
		sample, ok := snapshot[calcSource{input.Kind, input.Identifier}]
		if !ok {
			continue
		}
		if sample.value == nil || math.IsNaN(*sample.value) || math.IsInf(*sample.value, 0) {
			invalid = input.Identifier + " 不是有效数值"
			continue
		}
		values[i] = sample.value
		if sample.at.After(latest) {
			latest = sample.at
		}
		if sample.at.After(now.Add(time.Minute)) {
			invalid = input.Identifier + " 时间戳超前，请检查设备时钟"
		}
		if input.Kind == "TELEMETRY" && now.Sub(sample.at) > 5*time.Minute {
			stale = input.Identifier + " 超过 5 分钟未更新"
		}
	}
	result := calcEvaluate(d, values)
	if !latest.IsZero() {
		result.EventTime = rfc3339Millis(latest)
	}
	if stale != "" {
		result.Quality, result.Reason, result.Value = "STALE", stale, nil
	}
	if invalid != "" {
		result.Quality, result.Reason, result.Value = "ERROR", invalid, nil
	}
	return result
}

// Resolve all inputs in a single, read-only snapshot of Community. No derived
// output is ever inserted into a device's reported telemetry or attribute keys.
func calcSnapshots(ctx context.Context, identity nativeDeviceReadIdentity, requested map[string]map[calcSource]bool) (map[string]calcSnapshot, error) {
	out := map[string]calcSnapshot{}
	if len(requested) == 0 {
		return out, nil
	}
	if os.Getenv(readingsDSN) == "" {
		return nil, runtimeUpstreamError(nil)
	}
	raw, err := mustRawTenantID()
	if err != nil || normalizePrincipalID(raw) != identity.tenantID {
		return nil, &errs.Error{Code: errs.NotFound, Message: "device not found"}
	}
	pool, err := readingsPool()
	if err != nil {
		return nil, runtimeUpstreamError(err)
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return nil, runtimeUpstreamError(err)
	}
	defer tx.Rollback(ctx)
	for _, kind := range []string{"TELEMETRY", "ATTRIBUTE"} {
		var devices, keys []string
		for device, sources := range requested {
			for input := range sources {
				if input.kind == kind {
					devices = append(devices, device)
					keys = append(keys, input.key)
				}
			}
		}
		if len(devices) == 0 {
			continue
		}
		table := "public.telemetry_current_datas"
		if kind == "ATTRIBUTE" {
			table = "public.attribute_datas"
		}
		rows, err := tx.Query(ctx, `SELECT req.id, req.k, r.ts, r.number_v
    FROM unnest($2::text[],$3::text[]) AS req(id,k)
    JOIN public.devices d ON d.id=req.id AND d.tenant_id=$1
    JOIN `+table+` r ON r.device_id=d.id AND r.tenant_id=d.tenant_id AND r."key"=req.k`, raw, devices, keys)
		if err != nil {
			return nil, runtimeUpstreamError(err)
		}
		for rows.Next() {
			var id, key string
			var sample calcSample
			if err := rows.Scan(&id, &key, &sample.at, &sample.value); err != nil {
				rows.Close()
				return nil, runtimeUpstreamError(err)
			}
			if out[id] == nil {
				out[id] = calcSnapshot{}
			}
			out[id][calcSource{kind, key}] = sample
		}
		if err := rows.Err(); err != nil {
			return nil, runtimeUpstreamError(err)
		}
	}
	return out, nil
}

// Trend is a bounded reconstruction with the current formula. Mixing today's
// attributes into past telemetry or aligning samples by row index is unsafe.
func calcHistory(ctx context.Context, identity nativeDeviceReadIdentity, external string, r *CalcResult, now time.Time) {
	if r.Definition.Output != "TELEMETRY" || external == "" {
		return
	}
	if os.Getenv(postgresHistoryEnv) != "on" {
		r.HistoryReason = "未开启原始遥测历史读取"
		return
	}
	for _, input := range r.Definition.Inputs {
		if input.Kind != "TELEMETRY" {
			r.HistoryReason = "属性无历史版本，无法还原过去的计算值"
			return
		}
	}
	samples := map[int64][]*float64{}
	var times []time.Time
	for i, input := range r.Definition.Inputs {
		rows, _, err := historyPage(ctx, identity.tenantID, external, input.Identifier, now.Add(-time.Hour).UnixMilli(), now.UnixMilli(), 1, 60)
		if err != nil {
			r.HistoryReason = "原始遥测历史读取失败"
			return
		}
		for _, row := range rows {
			key := row.Ts.UnixMilli()
			if i == 0 {
				times = append(times, row.Ts)
				samples[key] = make([]*float64, len(r.Definition.Inputs))
			}
			if samples[key] == nil {
				continue
			}
			var v *float64
			if json.Unmarshal(row.Value, &v) == nil {
				samples[key][i] = v
			}
		}
	}
	for i := len(times) - 1; i >= 0; i-- {
		at := times[i]
		result := calcEvaluate(r.Definition, samples[at.UnixMilli()])
		if result.Value != nil {
			r.History = append(r.History, CalcPoint{rfc3339Millis(at), *result.Value})
		}
	}
	if len(r.History) == 0 {
		r.HistoryReason = "近一小时每项最近 60 条中没有同刻有效样本"
	}
}
