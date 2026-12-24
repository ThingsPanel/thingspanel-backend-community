package devicemetadata

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"time"

	"encore.app/internal/communityclient"
	"github.com/jackc/pgx/v5"
)

// Match the existing Community user and object hierarchies. Never infer a
// user's tenant from input or let a missing policy table authorize a write.
func checkRuntimePolicy(ctx context.Context, tx pgx.Tx, tenant, subject, resource string) error {
	var ok bool
	err := tx.QueryRow(ctx, `WITH RECURSIVE
 subjects(id,depth) AS (SELECT $1::text,0 UNION SELECT c.v1::text,s.depth+1 FROM subjects s JOIN public.casbin_rule c ON c.ptype='g' AND c.v0=s.id WHERE s.depth<10),
 objects(id,depth) AS (SELECT $3::text,0 UNION SELECT c.v1::text,o.depth+1 FROM objects o JOIN public.casbin_rule c ON c.ptype='g2' AND c.v0=o.id WHERE o.depth<10)
 SELECT EXISTS(SELECT FROM public.users WHERE id=$1 AND tenant_id=$2 AND status='N') AND
 (NOT EXISTS(SELECT FROM objects WHERE depth=1) OR
 EXISTS(SELECT FROM public.casbin_rule p JOIN subjects s ON s.id=p.v0 JOIN objects o ON o.id=p.v1 WHERE p.ptype='p' AND p.v2='allow'))`, subject, tenant, resource).Scan(&ok)
	if err != nil {
		return err
	}
	if !ok {
		return communityclient.ErrRejected
	}
	return nil
}

func enqueueWhenOnline(ctx context.Context, identity nativeDeviceWriteIdentity, command *nativeCommandAccepted) error {
	tenant, err := mustRawTenantID()
	if err != nil || normalizePrincipalID(tenant) != identity.tenantID || os.Getenv("TP_MQTT_INPUT_PROFILE") != "ingress_v1" {
		return communityclient.ErrRejected
	}
	pool, err := expectedPool()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		return insertExpectedCommand(ctx, tx, tenant, identity.subjectID, command)
	})
}

// Only called after the native command transaction checks the pinned model,
// authorizes the device and reserves a unique execution ID. The broker-cell
// dispatcher independently verifies this context before it can publish.
func insertExpectedCommand(ctx context.Context, tx pgx.Tx, tenant, subject string, c *nativeCommandAccepted) error {
	if err := checkRuntimePolicy(ctx, tx, tenant, subject, "api/v1/expected/data"); err != nil {
		return err
	}
	if c.timeoutSeconds < 1 || c.timeoutSeconds > 300 || c.identifier == "" || rejectDuplicateJSONKeys(c.parameters) != nil {
		return communityclient.ErrRejected
	}
	body := map[string]any{"method": c.identifier, "ack_timeout_seconds": c.timeoutSeconds}
	if runtimeParametersText(c.parameters) != "" {
		body["params"] = c.parameters
	}
	payload, err := json.Marshal(body)
	if err != nil || len(payload) > 512<<10 {
		return communityclient.ErrRejected
	}
	return persistExpected(ctx, tx, tenant, subject, c.runtimeID, c.executionID, "command", payload, c.expiresAt, c.label)
}

func persistExpected(ctx context.Context, tx pgx.Tx, tenant, subject, device, id, kind string, payload []byte, expiry *time.Time, label any) error {
	var persisted string
	err := tx.QueryRow(ctx, `INSERT INTO public.expected_datas(id,tenant_id,device_id,send_type,payload,created_at,status,expiry_time,label)
 SELECT $1::varchar,$2::varchar,$3::varchar,$7::varchar,$4::jsonb,now(),'pending',$5::timestamptz,$6 FROM public.devices
 WHERE tenant_id=$2 AND id=$3 AND is_enabled='enabled' AND activate_flag='active' AND ($5::timestamptz IS NULL OR $5>now())
 ON CONFLICT(id) DO NOTHING RETURNING payload::text`, id, tenant, device, string(payload), expiry, label, kind).Scan(&persisted)
	if err == pgx.ErrNoRows {
		return communityclient.ErrRejected
	}
	if err != nil {
		return err
	}
	digest := sha256.Sum256([]byte(persisted))
	_, err = tx.Exec(ctx, `INSERT INTO public.broker_expected_context(expected_id,tenant_id,device_id,caller_id,send_type,payload_sha256)
 VALUES($1,$2,$3,$4,$5,$6)`, id, tenant, device, subject, kind, hex.EncodeToString(digest[:]))
	return err
}
