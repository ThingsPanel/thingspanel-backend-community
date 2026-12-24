package devicemetadata

import (
	"context"
	"os"
	"strings"
	"time"

	"encore.app/internal/communityclient"
	"encore.dev/beta/errs"
	"github.com/jackc/pgx/v5"
)

// Current values may use PostgreSQL even when historical samples are stored
// elsewhere. Only opt in when both tables and the device registry share a DB.
const postgresHistoryEnv = "TP_HISTORY_READINGS_POSTGRES"

type historyTenantKey struct{}

func historyPage(ctx context.Context, tenant, device, key string, start, end int64, page, size int) ([]communityclient.HistoryReading, int64, error) {
	if os.Getenv(postgresHistoryEnv) != "on" {
		return nil, 0, runtimeUpstreamError(nil)
	}
	if strings.TrimSpace(os.Getenv(readingsDSN)) == "" {
		return nil, 0, runtimeUpstreamError(nil)
	}
	raw, worker := ctx.Value(historyTenantKey{}).(string)
	if !worker {
		var err error
		raw, err = mustRawTenantID()
		if err != nil {
			return nil, 0, err
		}
	}
	if strings.TrimSpace(raw) == "" || normalizePrincipalID(raw) != tenant {
		return nil, 0, &errs.Error{Code: errs.NotFound, Message: "device not found"}
	}
	pool, err := readingsPool()
	if err != nil {
		return nil, 0, runtimeUpstreamError(err)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return nil, 0, runtimeUpstreamError(err)
	}
	defer tx.Rollback(ctx)
	return readHistorySnapshot(ctx, tx, raw, device, key, start, end, page, size)
}

func readHistorySnapshot(ctx context.Context, tx pgx.Tx, raw, device, key string, start, end int64, page, size int) ([]communityclient.HistoryReading, int64, error) {
	const filter = ` FROM public.telemetry_datas WHERE tenant_id=$1 AND device_id=$2 AND "key"=$3 AND ts BETWEEN $4 AND $5`
	var owned bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.devices WHERE tenant_id=$1 AND id=$2)`, raw, device).Scan(&owned); err != nil {
		return nil, 0, runtimeUpstreamError(err)
	}
	if !owned {
		return nil, 0, &errs.Error{Code: errs.NotFound, Message: "device not found"}
	}
	var total int64
	if err := tx.QueryRow(ctx, "SELECT count(*)"+filter, raw, device, key, start, end).Scan(&total); err != nil {
		return nil, 0, runtimeUpstreamError(err)
	}
	rows, err := tx.Query(ctx, `SELECT ts,COALESCE(to_jsonb(number_v),to_jsonb(bool_v),to_jsonb(string_v),'null'::jsonb)`+filter+` ORDER BY ts DESC LIMIT $6 OFFSET $7`, raw, device, key, start, end, size, int64(page-1)*int64(size))
	if err != nil {
		return nil, 0, runtimeUpstreamError(err)
	}
	defer rows.Close()
	var result []communityclient.HistoryReading
	for rows.Next() {
		var ts int64
		row := communityclient.HistoryReading{Key: key}
		if err := rows.Scan(&ts, &row.Value); err != nil || ts <= 0 {
			return nil, 0, runtimeUpstreamError(err)
		}
		row.Ts = time.UnixMilli(ts).UTC()
		result = append(result, row)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, runtimeUpstreamError(err)
	}
	return result, total, nil
}
