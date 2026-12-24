package devicemetadata

import (
	"context"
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
}

func (s scopedReceiptReader) GetCommandStatus(ctx context.Context, id string) (communityclient.CommandStatus, error) {
	var out communityclient.CommandStatus
	parsed, err := uuid.Parse(id)
	if err != nil || parsed.String() != id {
		return out, pgx.ErrNoRows
	}
	err = s.tx.QueryRow(ctx, `SELECT device_id,state,NULLIF(last_error,''),CASE WHEN intent='expected.command' THEN idempotency_key ELSE '' END
 FROM public.broker_command_requests WHERE tenant_id=$1 AND device_id=$2 AND id=$3`, s.tenant, s.device, parsed.String()).Scan(&out.DeviceID, &out.Status, &out.ErrorMessage, &out.ExpectedID)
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
	if profile != "ingress_v1" {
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
	refreshNativeDeviceCommandsWithClient(ctx, identity, id, only, scopedReceiptReader{tx, raw, device})
}
