package devicemetadata

import (
	"context"
	"errors"
	"os"
	"strings"
	"time"

	"encore.app/internal/communityclient"
	"encore.dev/beta/errs"
	"github.com/jackc/pgx/v5"
)

func scanEventLog(row pgx.CollectableRow) (communityclient.EventRecord, error) {
	var item communityclient.EventRecord
	err := row.Scan(&item.ID, &item.Identify, &item.T, &item.Datum)
	if err == nil && (item.ID == "" || item.Identify == "" || item.T.IsZero()) {
		return item, errors.New("invalid event record")
	}
	return item, err
}

func eventPage(ctx context.Context, tenant, device, key string, page, size int) ([]communityclient.EventRecord, int64, error) {
	if strings.TrimSpace(os.Getenv(readingsDSN)) == "" {
		return nil, 0, runtimeUpstreamError(nil)
	}
	raw, err := mustRawTenantID()
	if err != nil || raw == "" || normalizePrincipalID(raw) != tenant {
		return nil, 0, &errs.Error{Code: errs.NotFound, Message: "device not found"}
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	pool, err := readingsPool()
	if err != nil {
		return nil, 0, runtimeUpstreamError(err)
	}
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return nil, 0, runtimeUpstreamError(err)
	}
	defer tx.Rollback(ctx)
	return readEventSnapshot(ctx, tx, raw, device, key, page, size)
}

// Check ownership, total and rows in the same read-only snapshot.
func readEventSnapshot(ctx context.Context, tx pgx.Tx, raw, device, key string, page, size int) ([]communityclient.EventRecord, int64, error) {
	var owned bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.devices WHERE tenant_id=$1 AND id=$2)`, raw, device).Scan(&owned); err != nil {
		return nil, 0, runtimeUpstreamError(err)
	}
	if !owned {
		return nil, 0, &errs.Error{Code: errs.NotFound, Message: "device not found"}
	}
	const filter = ` FROM public.event_datas WHERE tenant_id=$1 AND device_id=$2 AND ($3::text='' OR identify=$3)`
	var total int64
	if err := tx.QueryRow(ctx, "SELECT count(*)"+filter, raw, device, key).Scan(&total); err != nil {
		return nil, 0, runtimeUpstreamError(err)
	}
	rows, err := tx.Query(ctx, "SELECT id,identify,ts,data::text"+filter+" ORDER BY ts DESC,id DESC LIMIT $4 OFFSET $5", raw, device, key, size, int64(page-1)*int64(size))
	if err != nil {
		return nil, 0, runtimeUpstreamError(err)
	}
	items, err := pgx.CollectRows(rows, scanEventLog)
	if err != nil {
		return nil, 0, runtimeUpstreamError(err)
	}
	return items, total, nil
}
