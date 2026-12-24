package devicemetadata

import (
	"context"
	"errors"
	"os"
	"time"

	"encore.app/internal/communityclient"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type commandStatusReader interface {
	GetCommandStatus(context.Context, string) (communityclient.CommandStatus, error)
}

type scopedReceiptReader struct {
	tx             pgx.Tx
	tenant, device string
	ingress        bool
}

func (s scopedReceiptReader) GetCommandStatus(ctx context.Context, id string) (communityclient.CommandStatus, error) {
	var out communityclient.CommandStatus
	if parsed, err := uuid.Parse(id); s.ingress && err == nil {
		err = s.tx.QueryRow(ctx, `SELECT device_id,state,NULLIF(last_error,''),CASE WHEN intent='expected.command' THEN idempotency_key ELSE '' END
 FROM public.broker_command_requests WHERE tenant_id=$1 AND device_id=$2 AND id=$3`, s.tenant, s.device, parsed.String()).Scan(&out.DeviceID, &out.Status, &out.ErrorMessage, &out.ExpectedID)
		if !errors.Is(err, pgx.ErrNoRows) {
			return out, err
		}
	}
	// A cutover can leave short legacy operation IDs in flight.
	err := s.tx.QueryRow(ctx, `SELECT a.device_id,CASE COALESCE(a.status,'0')
 WHEN '0' THEN CASE WHEN now()-a.created_at>=interval '30 seconds' THEN 'timeout' ELSE 'accepted' END
 WHEN '1' THEN CASE WHEN now()-a.created_at>=interval '30 seconds' THEN 'timeout' ELSE 'published' END
 WHEN '2' THEN 'publish_failed' WHEN '3' THEN 'device_succeeded' WHEN '4' THEN 'device_failed' ELSE 'unknown' END,a.error_message
 FROM public.command_set_logs a JOIN public.devices d ON d.id=a.device_id
 WHERE d.tenant_id=$1 AND a.device_id=$2 AND a.message_id=$3 ORDER BY a.created_at DESC,a.id DESC LIMIT 1`, s.tenant, s.device, id).Scan(&out.DeviceID, &out.Status, &out.ErrorMessage)
	return out, err
}

func (s scopedReceiptReader) expected(ctx context.Context, id string) (communityclient.ExpectedRecord, error) {
	var row communityclient.ExpectedRecord
	err := s.tx.QueryRow(ctx, `SELECT id,device_id,status,COALESCE(message,'') FROM public.expected_datas
 WHERE tenant_id=$1 AND device_id=$2 AND id=$3 AND send_type='command'`, s.tenant, s.device, id).Scan(&row.ID, &row.DeviceID, &row.Status, &row.MessageID)
	return row, err
}

func refreshFromScopedReceipts(ctx context.Context, identity nativeDeviceReadIdentity, id, only string) {
	raw, err := mustRawTenantID()
	if err != nil || normalizePrincipalID(raw) != identity.tenantID || os.Getenv(readingsDSN) == "" {
		return
	}
	profile := os.Getenv("TP_MQTT_INPUT_PROFILE")
	if profile != "legacy" && profile != "ingress_v1" {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	device, err := loadRuntimeDeviceID(ctx, identity, id)
	if err != nil {
		return
	}
	pool, err := readingsPool()
	if err != nil {
		return
	}
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return
	}
	defer tx.Rollback(ctx)
	var owned bool
	if tx.QueryRow(ctx, "SELECT EXISTS(SELECT FROM public.devices WHERE tenant_id=$1 AND id=$2)", raw, device).Scan(&owned) != nil || !owned {
		return
	}
	refreshNativeDeviceCommandsWithClient(ctx, identity, id, only, scopedReceiptReader{tx, raw, device, profile == "ingress_v1"})
}
