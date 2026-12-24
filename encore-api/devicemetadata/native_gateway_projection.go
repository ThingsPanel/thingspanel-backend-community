package devicemetadata

import (
	"context"
	"encoding/json"
	"os"
	"time"

	"encore.app/platformconfig"
	"encore.app/platformconfig/store"
	"github.com/google/uuid"
)

type gatewayIntent struct {
	Config       *store.GatewayChildRegistration `json:"childConfiguration,omitempty"`
	Register     bool                            `json:"registerChild"`
	Name, Number string                          `json:"-"`
	Version      int                             `json:"projectionVersion"`
	Child        string                          `json:"deviceId"`
	Parent       string                          `json:"gatewayId"`
	Address      string                          `json:"subdeviceAddress"`
	Previous     string                          `json:"previousGatewayId"`
	OldAddress   string                          `json:"previousAddress"`
	Operations   []string                        `json:"batchOperations"`
}

func applyRuntimeGateway(ctx context.Context, item runtimeOutboxItem) runtimeApplyOutcome {
	failed := func(code string) runtimeApplyOutcome { return runtimeApplyOutcome{FailureCode: code, Retryable: true} }
	var intent gatewayIntent
	if json.Unmarshal(item.Desired, &intent) != nil || intent.Version != 1 || intent.Child != item.DeviceID || len(intent.Operations) > 100 {
		return failed("GATEWAY_SNAPSHOT_REQUIRED")
	}
	// A configured provider must have provisioned both ends. Never infer ownership
	// from matching IDs or take over imported, externally managed bindings.
	provider := os.Getenv("TP_GATEWAY_RUNTIME_PROVIDER_ID")
	if id, e := uuid.Parse(provider); e != nil || id == uuid.Nil || id.String() != provider || provider == ImportedCommunityRuntimeProviderID {
		return failed("RUNTIME_IDENTITY_UNKNOWN")
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	tx, err := beginTenantScopedSQLTx(ctx, item.TenantID, false)
	if err != nil {
		return failed("GATEWAY_READ_FAILED")
	}
	defer tx.Rollback()
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('device-gateway-tree:' || $1::text,72311028))`, item.TenantID); err != nil {
		return failed("GATEWAY_READ_FAILED")
	}
	raw, _ := json.Marshal(intent.Operations)
	// Each operation receives its own receipt, but one successful owner
	// transaction already proves every member of this exact sealed batch.
	if len(intent.Operations) > 1 {
		var confirmed bool
		err = tx.QueryRow(ctx, `SELECT EXISTS(
          SELECT 1 FROM device_runtime_outbox WHERE tenant_id=$1 AND kind='gateway_binding'
          AND operation_id IN (SELECT value::uuid FROM jsonb_array_elements_text($2::jsonb))
          AND state='applied' AND desired->'batchOperations'=$2::jsonb AND desired->>'projectionVersion'='1')`,
			item.TenantID, raw).Scan(&confirmed)
		if err != nil {
			return failed("GATEWAY_READ_FAILED")
		}
		if confirmed {
			return runtimeApplyOutcome{Applied: true}
		}
	}
	rows, err := tx.Query(ctx, `SELECT o.id::text,o.desired,d.name,d.device_number FROM device_runtime_outbox o
 JOIN devices d ON d.id=o.device_id AND d.tenant_id=o.tenant_id AND d.deleted_at IS NULL AND d.device_kind='subdevice'
 LEFT JOIN gateway_memberships m ON m.tenant_id=o.tenant_id AND m.child_device_id=o.device_id
 WHERE o.tenant_id=$1 AND o.kind='gateway_binding' AND (o.id=$2 OR o.operation_id IN
 (SELECT value::uuid FROM jsonb_array_elements_text(COALESCE(NULLIF($3::jsonb,'null'::jsonb),'[]'::jsonb))))
 AND o.desired->>'deviceId'=o.device_id::text
 AND (o.desired->>'gatewayId') IS NOT DISTINCT FROM m.gateway_device_id::text
 AND (o.desired->>'subdeviceAddress') IS NOT DISTINCT FROM m.subdevice_address
 AND NOT EXISTS (SELECT 1 FROM device_runtime_outbox n WHERE n.tenant_id=o.tenant_id AND n.device_id=o.device_id AND n.kind=o.kind AND n.generation>o.generation)
 ORDER BY o.device_id FOR SHARE OF d`, item.TenantID, item.EventID, raw)
	if err != nil {
		return failed("GATEWAY_READ_FAILED")
	}
	defer rows.Close()
	var intents []gatewayIntent
	found := false
	for rows.Next() {
		var event string
		var payload []byte
		var v gatewayIntent
		if rows.Scan(&event, &payload, &v.Name, &v.Number) != nil || json.Unmarshal(payload, &v) != nil || v.Version != 1 {
			return failed("GATEWAY_READ_FAILED")
		}
		if event == item.EventID {
			found = true
		}
		intents = append(intents, v)
	}
	if rows.Err() != nil || !found || len(intents) != max(1, len(intent.Operations)) {
		return failed("GATEWAY_SNAPSHOT_STALE")
	}
	rows.Close()
	mapped := map[string]string{}
	ids := make([]string, 0, 3*len(intents))
	for _, v := range intents {
		for _, id := range []string{v.Child, v.Previous, v.Parent} {
			if id != "" {
				ids = append(ids, id)
			}
		}
	}
	wanted, _ := json.Marshal(ids)
	bindings, err := tx.Query(ctx, `SELECT b.device_id::text,b.runtime_external_id FROM device_access_bindings b
 JOIN devices d ON d.id=b.device_id AND d.tenant_id=b.tenant_id
 WHERE b.tenant_id=$1 AND b.device_id IN (SELECT value::uuid FROM jsonb_array_elements_text($2::jsonb))
 AND b.runtime_provider_id=$3 AND b.runtime_namespace='community' AND d.deleted_at IS NULL
 ORDER BY b.device_id FOR SHARE OF b,d`, item.TenantID, wanted, provider)
	if err != nil {
		return failed("GATEWAY_READ_FAILED")
	}
	defer bindings.Close()
	for bindings.Next() {
		var id, external string
		if bindings.Scan(&id, &external) != nil {
			return failed("GATEWAY_READ_FAILED")
		}
		mapped[id] = external
	}
	if bindings.Err() != nil {
		return failed("GATEWAY_READ_FAILED")
	}
	bindings.Close()
	for _, id := range ids {
		if mapped[id] == "" {
			return failed("RUNTIME_IDENTITY_UNKNOWN")
		}
	}
	var registered []string
	req := &platformconfig.GatewayProjection{Tenant: item.TenantID}
	for _, v := range intents {
		move := store.GatewayMove{Child: mapped[v.Child], Parent: mapped[v.Parent], Address: v.Address, Previous: mapped[v.Previous], OldAddress: v.OldAddress}
		if v.Register {
			if move.Child != v.Child || move.Parent == "" || move.Parent != v.Parent || move.Previous != "" {
				return failed("GATEWAY_SNAPSHOT_STALE")
			}
			registered = append(registered, v.Child)
			if v.Config == nil {
				v.Config = &store.GatewayChildRegistration{}
			}
			v.Config.Name, v.Config.Number = v.Name, v.Number
			move.Registration = v.Config
		}
		req.Moves = append(req.Moves, move)
	}
	if err = platformconfig.ProjectGatewayMemberships(ctx, req); err != nil {
		return failed("GATEWAY_RUNTIME_UNCONFIRMED")
	}
	// A committed owner transaction confirms activation of newly provisioned
	// children only. An ordinary attach must never activate an existing device.
	// A lost metadata commit can retry against the same owner reservation.
	if len(registered) > 0 {
		children, _ := json.Marshal(registered)
		if _, err := tx.Exec(ctx, `UPDATE devices SET activation_state='active', activation_time_source='runtime_confirmation',
 activated_at=clock_timestamp(),resource_version=resource_version+1,updated_at=clock_timestamp(),updated_by='runtime'
 WHERE tenant_id=$1 AND device_kind='subdevice' AND activation_state='inactive' AND deleted_at IS NULL
 AND id IN (SELECT value::uuid FROM jsonb_array_elements_text($2::jsonb))`, item.TenantID, children); err != nil {
			return failed("GATEWAY_ACTIVATION_UNCONFIRMED")
		}
		if err := tx.Commit(); err != nil {
			return failed("GATEWAY_ACTIVATION_UNCONFIRMED")
		}
	}
	return runtimeApplyOutcome{Applied: true}
}
