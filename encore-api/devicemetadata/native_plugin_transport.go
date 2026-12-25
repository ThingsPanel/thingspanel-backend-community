package devicemetadata

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"encore.app/internal/runtimeowner"
	"encore.app/pkg/dbx"
	"encore.dev/beta/errs"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"project/pkg/pluginruntime"
)

var pluginStore = sync.OnceValues(func() (*gorm.DB, error) {
	dsn := os.Getenv("TP_PLUGIN_RUNTIME_POSTGRES_DSN")
	if dsn == "" {
		return nil, errors.New("plugin store unavailable")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		return nil, err
	}
	cfg.ConnectTimeout = 3 * time.Second
	pool := stdlib.OpenDB(*cfg)
	pool.SetMaxOpenConns(6)
	pool.SetMaxIdleConns(2)
	return gorm.Open(postgres.New(postgres.Config{Conn: pool}), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent), DisableAutomaticPing: true})
})

type pluginRequest struct {
	ID           string              `json:"device_id"`
	Number       string              `json:"device_number"`
	Voucher      string              `json:"voucher"`
	Kind         string              `json:"device_type"`
	Service      string              `json:"service_identifier"`
	Page         int                 `json:"page"`
	Size         int                 `json:"page_size"`
	Applications []pluginApplication `json:"applications"`
}
type pluginResponse struct {
	Code         int                 `json:"code"`
	Data         any                 `json:"data"`
	Applications []pluginApplication `json:"applications,omitempty"`
}

//encore:api public raw sensitive method=POST path=/api/v1/plugin/heartbeat
func (s *Service) PluginHeartbeat(w http.ResponseWriter, r *http.Request) {
	servePlugin(w, r, "heartbeat")
}

//encore:api public raw sensitive method=POST path=/api/v1/plugin/device/config
func (s *Service) PluginConfiguration(w http.ResponseWriter, r *http.Request) {
	servePlugin(w, r, "config")
}

//encore:api public raw sensitive method=POST path=/api/v1/plugin/device/applied
func (s *Service) PluginApplied(w http.ResponseWriter, r *http.Request) { servePlugin(w, r, "applied") }

//encore:api public raw sensitive method=POST path=/api/v1/plugin/devices
func (s *Service) PluginDevices(w http.ResponseWriter, r *http.Request) { servePlugin(w, r, "devices") }

//encore:api public raw sensitive method=POST path=/api/v1/plugin/modbus/direct-devices
func (s *Service) PluginDirectDevices(w http.ResponseWriter, r *http.Request) {
	servePlugin(w, r, "direct")
}

func servePlugin(w http.ResponseWriter, r *http.Request, op string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	reply := func(code int, v pluginResponse) { v.Code = code; w.WriteHeader(code); _ = json.NewEncoder(w).Encode(v) }
	reject := func(code int) { reply(code, pluginResponse{}) }
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || len(r.Header.Values("Authorization")) != 1 || token == "" {
		reject(401)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	store, e := pluginStore()
	if e != nil {
		reject(503)
		return
	}
	identity, e := pluginruntime.Authenticate(ctx, store, token)
	if e != nil {
		if pluginruntime.Denied(e) {
			reject(401)
		} else {
			reject(503)
		}
		return
	}
	var q pluginRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&q) != nil || decoder.Decode(new(any)) != io.EOF {
		reject(400)
		return
	}
	service := identity.ServiceIdentifier
	if op == "heartbeat" {
		if !(service == "HTTP" && q.Service == "HTTP" || service == "MODBUS" && (q.Service == "MODBUS_TCP" || q.Service == "MODBUS_RTU")) {
			reject(403)
			return
		}
		reply(200, pluginResponse{})
		return
	}
	if op == "applied" {
		if len(q.Applications) < 1 || len(q.Applications) > 248 {
			reject(400)
			return
		}
		err := confirmPluginBatch(ctx, store, token, identity, q.Applications)
		if err != nil {
			reject(409)
			return
		}
		reply(200, pluginResponse{Data: map[string]any{"applications": q.Applications}})
		return
	}
	if op == "devices" && (service != "HTTP" || q.Service != "HTTP" || q.Kind != "1" || q.Page < 1 || q.Page > 256 || q.Size < 1 || q.Size > 100) ||
		op == "direct" && service != "MODBUS" {
		reject(403)
		return
	}
	if op == "config" {
		if service == "MODBUS" {
			var v struct {
				Reg string `json:"reg_pkg"`
			}
			if q.ID != "" || q.Number != "" || json.Unmarshal([]byte(q.Voucher), &v) != nil || len(v.Reg) < 8 {
				reject(400)
				return
			}
			q.Voucher = v.Reg
		} else if (q.ID == "") == (q.Number == "") || q.Voucher != "" {
			reject(400)
			return
		}
	}
	res, err := readPluginConfiguration(ctx, identity, op, q)
	if err != nil {
		if errs.Code(err) == errs.NotFound || errs.Code(err) == errs.FailedPrecondition {
			reject(404)
		} else {
			reject(503)
		}
		return
	}
	reply(200, res)
}

func (d *pluginDevice) application(id *pluginruntime.Identity) pluginApplication {
	// A receipt captured before installation rotation is invalid even when
	// both installations were authorized for the same physical device.
	a := d.app
	sum := sha256.Sum256([]byte(id.InstanceID + "\n" + a.Event + "\n" + a.Digest))
	a.Digest = hex.EncodeToString(sum[:])
	return a
}

func pluginIDs(ctx context.Context, tx dbx.Tx, tenant, op, service string, q pluginRequest) ([]string, error) {
	const base = `SELECT d.id::text FROM devices d JOIN device_access_bindings b ON b.tenant_id=d.tenant_id AND b.device_id=d.id
 JOIN device_access_templates t ON t.tenant_id=d.tenant_id AND t.id=b.template_id
 JOIN device_runtime_outbox o ON o.tenant_id=b.tenant_id AND o.device_id=b.device_id AND o.generation=b.configuration_generation AND o.kind='device_activation'
 LEFT JOIN gateway_memberships g ON g.tenant_id=d.tenant_id AND g.child_device_id=d.id
 WHERE d.tenant_id=$1 AND d.deleted_at IS NULL AND t.deleted_at IS NULL AND d.administrative_state='enabled' AND t.administrative_state='enabled' AND `
	var query string
	args := []any{tenant}
	switch {
	case op == "children":
		query = `d.device_kind='subdevice' AND g.gateway_device_id=$2`
		args = append(args, q.ID)
	case op == "direct":
		query = `d.device_kind='standalone' AND t.configuration->'access'->>'protocol'='MODBUS_TCP'`
	case service == "HTTP":
		query = `d.device_kind='standalone' AND t.configuration->'access'->>'protocol'='HTTP'`
		if op == "config" {
			query += ` AND ((d.id::text=$2 AND $2<>'') OR (d.device_number=$3 AND $3<>''))`
			args = append(args, q.ID, q.Number)
		}
	default:
		query = `d.device_kind='gateway' AND t.configuration->'access'->>'protocol' IN ('MODBUS_TCP','MODBUS_RTU') AND b.device_parameters->>'reg_pkg'=$2`
		args = append(args, q.Voucher)
	}
	rows, e := tx.Query(ctx, base+query+" ORDER BY d.id LIMIT 25601", args...)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if e = rows.Scan(&id); e != nil {
			return nil, e
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// Configuration reads and confirmations must agree on the entire batch.
// Lock the gateway before its children, in stable ID order, on both paths.
func pluginChildren(ctx context.Context, tx dbx.Tx, gateway *pluginDevice) ([]*pluginDevice, error) {
	ids, err := pluginIDs(ctx, tx, gateway.app.Tenant, "children", "MODBUS", pluginRequest{ID: gateway.app.Device})
	if err != nil {
		return nil, err
	}
	var children []*pluginDevice
	for _, id := range ids {
		child, err := loadPluginDevice(ctx, tx, gateway.app.Tenant, id, false)
		if err != nil {
			if errs.Code(err) == errs.FailedPrecondition || errs.Code(err) == errs.NotFound {
				continue
			}
			return nil, err
		}
		if child.target.Protocol != gateway.target.Protocol || child.target.Parent != gateway.target.ID || child.target.Kind != "subdevice" || len(children) >= 247 {
			return nil, pluginDenied()
		}
		children = append(children, child)
	}
	return children, nil
}

func readPluginConfiguration(ctx context.Context, id *pluginruntime.Identity, op string, q pluginRequest) (pluginResponse, error) {
	var out pluginResponse
	list := []map[string]any{}
	scope := "TP_MODBUS_PLUGIN_TENANTS"
	if id.ServiceIdentifier == "HTTP" {
		scope = "TP_HTTP_PLUGIN_TENANTS"
	}
	for _, raw := range strings.Split(os.Getenv(scope), ",") {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		tenant := normalizePrincipalID(strings.TrimSpace(raw))
		tx, e := beginTenantScopedSQLTx(ctx, tenant, false)
		if e != nil {
			return out, e
		}
		err := func() error {
			defer tx.Rollback()
			ids, e := pluginIDs(ctx, tx, tenant, op, id.ServiceIdentifier, q)
			if e != nil {
				return e
			}
			if len(ids) > 25600 {
				return pluginDenied()
			}
			for _, key := range ids {
				d, e := loadPluginDevice(ctx, tx, tenant, key, false)
				if e != nil {
					if errs.Code(e) == errs.FailedPrecondition || errs.Code(e) == errs.NotFound {
						continue
					}
					return e
				}
				switch op {
				case "direct":
					if d.target.Protocol != "MODBUS_TCP" || d.target.Kind != "standalone" {
						return pluginDenied()
					}
					list = append(list, map[string]any{"id": key, "host": d.host, "port": d.port, "unit_id": d.unit, "protocol_config_template": d.commands, "application": d.application(id)})
				case "devices":
					if d.target.Protocol != "HTTP" {
						return pluginDenied()
					}
					list = append(list, map[string]any{"id": key, "device_number": d.target.Number, "application": d.application(id)})
				default:
					if out.Data != nil {
						return pluginDenied()
					}
					out.Applications = []pluginApplication{d.application(id)}
					if id.ServiceIdentifier == "HTTP" {
						if d.target.Protocol != "HTTP" || (q.Number != "" && q.Number != d.target.Number) {
							return pluginDenied()
						}
						protector, e := NewCredentialSecretProtectorFromEnv()
						if e != nil {
							return e
						}
						v, ok, e := loadCredentialVoucher(ctx, tx, protector, tenant, key, `id=$3 AND kind='token' AND status IN ('active','pending') AND (expires_at IS NULL OR expires_at>NOW())`, d.credential)
						var token struct{ Username string }
						if e != nil || !ok || json.Unmarshal([]byte(v), &token) != nil || token.Username == "" {
							return pluginDenied()
						}
						out.Data = map[string]any{"id": key, "device_number": d.target.Number, "protocol_type": "HTTP", "device_type": "1", "voucher": token.Username}
						continue
					}
					if d.target.Kind != "gateway" || d.reg != q.Voucher {
						return pluginDenied()
					}
					children, e := pluginChildren(ctx, tx, d)
					if e != nil {
						return e
					}
					subs := []map[string]any{}
					for _, child := range children {
						subs = append(subs, map[string]any{"device_id": child.target.ID, "device_number": child.target.Number, "sub_device_addr": child.target.Address, "protocol_config_template": child.commands})
						out.Applications = append(out.Applications, child.application(id))
					}
					out.Data = map[string]any{"id": key, "device_number": d.target.Number, "device_type": "2", "protocol_type": d.target.Protocol, "sub_devices": subs}
				}
			}
			return nil
		}()
		if err != nil {
			return out, err
		}
	}
	if op == "config" {
		if out.Data == nil {
			return out, pluginMissing()
		}
	} else {
		total := len(list)
		if op == "devices" {
			list = list[min((q.Page-1)*q.Size, total):min(q.Page*q.Size, total)]
		}
		out.Data = map[string]any{"list": list, "total": total}
	}
	return out, nil
}

func confirmPluginBatch(ctx context.Context, store *gorm.DB, token string, id *pluginruntime.Identity, apps []pluginApplication) error {
	if len(apps) == 0 || len(apps) > 248 {
		return pluginDenied()
	}
	tenant := apps[0].Tenant
	raw := pluginTenant(id.ServiceIdentifier, tenant)
	if raw == "" {
		return pluginDenied()
	}
	tx, e := beginTenantScopedSQLTx(ctx, tenant, false)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	var targets []runtimeowner.PluginTarget
	root, e := loadPluginDevice(ctx, tx, tenant, apps[0].Device, false)
	if e != nil {
		return e
	}
	if root.target.Kind == "subdevice" || (id.ServiceIdentifier == "HTTP") != (root.target.Protocol == "HTTP") {
		return pluginDenied()
	}
	batch := []*pluginDevice{root}
	if root.target.Kind == "gateway" {
		children, err := pluginChildren(ctx, tx, root)
		if err != nil {
			return err
		}
		batch = append(batch, children...)
	}
	if len(batch) != len(apps) {
		return pluginDenied()
	}
	for i, d := range batch {
		if d.application(id) != apps[i] {
			return pluginDenied()
		}
		d.target.Replay = d.state == "applied"
		targets = append(targets, d.target)
	}
	for i, d := range batch {
		if d.state == "applied" {
			continue
		}
		a := apps[i]
		receipt := runtimeReceipt{EventID: a.Event, TenantID: tenant, DeviceID: a.Device, Generation: a.Generation, ContentDigest: d.app.Digest, State: runtimeReceiptApplied}
		if _, e = recordRuntimeReceiptTx(ctx, tx, receipt); e != nil {
			return e
		}
		if d.credential != "" {
			change, _ := json.Marshal(credentialChangeDesired{Change: "activation", CredentialID: d.credential})
			if e = applyCredentialChangeReceiptTx(ctx, tx, tenant, a.Device, change); e != nil {
				return e
			}
		}
		if _, e = tx.Exec(ctx, `UPDATE device_access_bindings SET runtime_provider_id=$3,runtime_namespace='community',runtime_external_id=$4,
     updated_at=NOW(),updated_by='runtime' WHERE tenant_id=$1 AND device_id=$2 AND configuration_generation=$5`, tenant, a.Device, pluginProvider(), a.Device, a.Generation); e != nil {
			return e
		}
		if _, e = tx.Exec(ctx, `UPDATE devices SET activation_state='active',activation_time_source='runtime_confirmation',activated_at=clock_timestamp(),
     resource_version=resource_version+1,updated_at=NOW(),updated_by='runtime' WHERE tenant_id=$1 AND id=$2 AND activation_state='inactive'`, tenant, a.Device); e != nil {
			return e
		}
	}
	live, err := pluginruntime.Authenticate(ctx, store, token)
	if err != nil || *live != *id {
		return pluginDenied()
	}
	if err = runtimeowner.ApplyPluginTargets(ctx, store, raw, os.Getenv("TP_SOURCE_DEPLOYMENT_ID"), targets); err != nil {
		return err
	}
	return tx.Commit()
}
