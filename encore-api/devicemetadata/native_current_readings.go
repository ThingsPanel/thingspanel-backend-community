package devicemetadata

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"time"

	"encore.app/internal/nativehttp"
	"encore.app/internal/tenantidentity"
	"encore.dev"
	"encore.dev/beta/errs"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"net/http"
)

// Set only when the authoritative current data and device registry share
// PostgreSQL. Provision a SELECT-only role for the three tables below.
const readingsDSN = "TP_CURRENT_READINGS_POSTGRES_DSN"

var readingsPool = sync.OnceValues(func() (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(os.Getenv(readingsDSN))
	if err != nil {
		return nil, err
	}
	cfg.MaxConns = 8
	cfg.MinConns = 0
	return pgxpool.NewWithConfig(context.Background(), cfg)
})

type currentReading struct {
	Label, Unit string
	Key         string
	AttributeID *string
	Ts          time.Time
	Value       json.RawMessage
}

// A missing runtime registration is normal only for latest telemetry on
// an authorized, inactive device without a binding. Identity mode still
// needs to look up the native ID because real readings may exist.
func loadReadingTarget(ctx context.Context, identity nativeDeviceReadIdentity, id string, latestTelemetry bool) (string, bool, error) {
	device, err := loadRuntimeDevice(ctx, identity, id)
	if err != nil {
		return "", false, err
	}
	allowMissing := latestTelemetry && device.RuntimeRef == nil && device.ActivationState == "inactive"
	external, err := resolveRuntimeDeviceID(device.RuntimeRef, id)
	if allowMissing && err == errRuntimeUnregistered {
		return "", true, nil
	}
	return external, allowMissing, err
}

func currentReadings(ctx context.Context, tenant, device, kind string, allowMissing bool) ([]currentReading, error) {
	if allowMissing && device == "" {
		return []currentReading{}, nil
	}
	if os.Getenv(readingsDSN) == "" || kind == "latest-telemetry" && os.Getenv(postgresHistoryEnv) != "on" {
		return nil, runtimeUpstreamError(nil)
	}
	raw, err := mustRawTenantID()
	if err != nil || tenantidentity.NormalizePrincipalID(raw) != tenant {
		return nil, &errs.Error{Code: errs.NotFound, Message: "device not found"}
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	pool, err := readingsPool()
	if err != nil {
		return nil, runtimeUpstreamError(err)
	}
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return nil, runtimeUpstreamError(err)
	}
	defer tx.Rollback(ctx)
	return readCurrentSnapshot(ctx, tx, raw, device, kind, allowMissing)
}

func readCurrentSnapshot(ctx context.Context, tx pgx.Tx, tenant, device, kind string, allowMissing bool) ([]currentReading, error) {
	var owner string
	err := tx.QueryRow(ctx, "SELECT tenant_id FROM public.devices WHERE id=$1 AND tenant_id=$2", device, tenant).Scan(&owner)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, runtimeUpstreamError(err)
	}
	if allowMissing && errors.Is(err, pgx.ErrNoRows) {
		// Check existence only, in the same snapshot. A foreign owner must
		// retain the original not-found response.
		var exists bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM public.devices WHERE id=$1)", device).Scan(&exists); err != nil {
			return nil, runtimeUpstreamError(err)
		}
		if !exists {
			return []currentReading{}, nil
		}
	}
	if strings.TrimSpace(owner) == "" || owner != tenant {
		return nil, &errs.Error{Code: errs.NotFound, Message: "device not found"}
	}
	const where = " WHERE device_id=$1 AND tenant_id=$2 "
	var query string
	switch kind {
	case "attribute":
		query = `SELECT "key",ts,number_v,bool_v,string_v,id::text FROM public.attribute_datas` + where + ` ORDER BY "key"`
	case "telemetry":
		query = `SELECT "key",ts,number_v,bool_v,string_v,NULL::text FROM public.telemetry_current_datas` + where + ` ORDER BY "key"`
	case "latest-telemetry":
		query = `SELECT "key",to_timestamp(ts/1000.0),number_v,bool_v,string_v,NULL::text FROM public.telemetry_datas` + where + ` ORDER BY ts DESC,"key" LIMIT 1`
	default:
		return nil, invalidGroupQuery("unsupported reading kind")
	}
	rows, err := tx.Query(ctx, query, device, owner)
	if err != nil {
		return nil, runtimeUpstreamError(err)
	}
	defer rows.Close()
	result := []currentReading{}
	for rows.Next() {
		var entry currentReading
		var num *float64
		var flag *bool
		var text *string
		if err := rows.Scan(&entry.Key, &entry.Ts, &num, &flag, &text, &entry.AttributeID); err != nil || entry.Key == "" || entry.Ts.IsZero() {
			return nil, runtimeUpstreamError(err)
		}
		var v any
		switch {
		case num != nil:
			v = *num
		case flag != nil:
			v = *flag
		case text != nil:
			v = *text
		}
		entry.Value, err = json.Marshal(v)
		if err != nil {
			return nil, runtimeUpstreamError(err)
		}
		result = append(result, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, runtimeUpstreamError(err)
	}
	if len(result) > 0 && kind != "latest-telemetry" && os.Getenv("TP_CURRENT_READING_TEMPLATE_METADATA") == "on" {
		if err := loadCurrentDisplay(ctx, tx, tenant, device, kind, result); err != nil {
			return nil, runtimeUpstreamError(err)
		}
	}
	return result, nil
}

// Only current values on legacy templates may use mutable display metadata.
// Never reinterpret history or overlay a pinned native model with a stale template.
func loadCurrentDisplay(ctx context.Context, tx pgx.Tx, tenant, device, kind string, readings []currentReading) error {
	table := "public.device_model_telemetry"
	if kind == "attribute" {
		table = "public.device_model_attributes"
	} else if kind != "telemetry" {
		return errors.New("unsupported display kind")
	}
	rows, err := tx.Query(ctx, `SELECT m.data_identifier,COALESCE(m.data_name,''),COALESCE(m.unit,'')
 FROM public.devices d
 JOIN public.device_configs c ON c.id=d.device_config_id AND c.tenant_id=d.tenant_id
 JOIN public.device_templates t ON t.id=c.device_template_id AND t.tenant_id=d.tenant_id
 JOIN `+table+` m ON m.device_template_id=t.id AND m.tenant_id=d.tenant_id
 WHERE d.id=$1 AND d.tenant_id=$2 AND c.native_thing_model_id IS NULL
 AND c.native_thing_model_snapshot_id IS NULL AND c.native_thing_model_revision IS NULL`, device, tenant)
	if err != nil {
		return err
	}
	defer rows.Close()
	fields := make(map[string]*currentReading, len(readings))
	for i := range readings {
		fields[readings[i].Key] = &readings[i]
	}
	for rows.Next() {
		var key, label, unit string
		if err := rows.Scan(&key, &label, &unit); err != nil {
			return err
		}
		if field := fields[key]; field != nil {
			field.Label, field.Unit = label, unit
		}
	}
	return rows.Err()
}

//encore:api auth raw sensitive method=GET path=/api/v2/devices/:deviceID/latest-telemetry
func (s *Service) LatestTelemetrySample(w http.ResponseWriter, r *http.Request) {
	rid := newID()
	row, err := latestTelemetrySample(r)
	if err != nil {
		nativehttp.WriteProblem(w, rid, r.URL.Path, err, 0, true)
		return
	}
	nativehttp.WriteJSON(w, rid, r.URL.Path, 200, "", map[string]any{"data": row, "meta": RequestMeta{RequestID: rid}})
}

func latestTelemetrySample(r *http.Request) (*NativeReading, error) {
	identity, err := currentNativeDeviceReadIdentity()
	if err != nil {
		return nil, err
	}
	if _, err = parseNativeReadValues(r, nil); err != nil {
		return nil, err
	}
	id, err := nativeReadUUID(encore.CurrentRequest().PathParams.Get("deviceID"))
	if err != nil {
		return nil, err
	}
	device, allowMissing, err := loadReadingTarget(r.Context(), identity, id, true)
	if err != nil {
		return nil, err
	}
	rows, err := currentReadings(r.Context(), identity.tenantID, device, "latest-telemetry", allowMissing)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	row := rows[0]
	observed := rfc3339Millis(row.Ts)
	return &NativeReading{DeviceID: id, Identifier: row.Key, Kind: "telemetry", Value: row.Value, ObservedAt: observed, SampleID: "legacy-history:" + row.Key + ":" + observed, Aggregation: "raw"}, nil
}
