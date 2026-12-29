package servicecredential

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/go-basic/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"project/internal/dal"
	"project/internal/model"
)

// Discovery is the explicit tenant owner's one approved station after browser
// consent. It never asks the generic plugin voucher endpoint to enumerate
// another tenant's account. Only the existing platform external device number,
// generic non-private name, and whether it is already bound are returned.
// The successful Connect verified vendor access; discovery does not fabricate
// telemetry or claim online status. The real binding workflow must revalidate
// owner and exact discovery number before creating any device.
type netatmoDiscDevice struct {
	Name           string `json:"device_name"`
	Number         string `json:"device_number"`
	IsBind         bool   `json:"is_bind"`
	ProtocolConfig string `json:"protocol_config"`
}

// Both discovery and import lock the same active native owner/access/consent.
// The import holds these rows through the existing platform device transaction.
func lockNetatmoDiscovery(ctx context.Context, tx *sql.Tx, owner OwnerPrincipal, access string, policy *netatmoPolicy) (string, error) {
	if tx == nil || policy == nil {
		return "", ErrDenied
	}
	entry, app, e := policy.resolve(owner, access)
	if e != nil {
		return "", e
	}
	n, e := lockNetatmoConnect(ctx, tx, owner, access)
	if e != nil || n.status != "ready" {
		return "", ErrDenied
	}
	var station, hash, issuer string
	var version, rev int64
	e = tx.QueryRowContext(ctx, `SELECT target_station,app_sha256,issuer_user_id,issuer_auth_version,authorized_revision FROM service_access_netatmo_connect
 WHERE access_id=$1 AND tenant_id=$2 AND service_plugin_id=$3 AND phase='authorized' FOR UPDATE`, n.s.AccessID, n.s.TenantID, n.s.ServicePluginID).Scan(&station, &hash, &issuer, &version, &rev)
	if e != nil || station != entry.Station || hash != app.fingerprint() || issuer != owner.UserID || version != owner.AuthVersion || rev <= 0 || rev > n.revision {
		return "", ErrDenied
	}
	return netatmoExternalNumber(station), nil
}

func netatmoDeviceNumber(tenant, access, external string) string {
	sum := sha256.Sum256([]byte(tenant + ":" + access + ":" + external))
	return "svc-" + hex.EncodeToString(sum[:])[:32]
}
func boundNetatmoDevice(ctx context.Context, tx *sql.Tx, owner OwnerPrincipal, access, external string) (string, error) {
	var id string
	e := tx.QueryRowContext(ctx, `SELECT d.id FROM devices d JOIN service_access_netatmo_binding b ON b.device_id=d.id AND b.access_id=d.service_access_id AND b.tenant_id=d.tenant_id WHERE d.tenant_id=$1 AND d.service_access_id=$2 AND d.access_way='B' AND d.protocol_config->>'device_number'=$3 AND d.device_number=$4 AND b.external_number=$3 FOR UPDATE OF d,b`, owner.TenantID, access, external, netatmoDeviceNumber(owner.TenantID, access, external)).Scan(&id)
	if errors.Is(e, sql.ErrNoRows) {
		return "", nil
	}
	if e != nil {
		return "", ErrUnavailable
	}
	return id, nil
}
func (g *GrantStore) netatmoDiscovery(ctx context.Context, owner OwnerPrincipal, access string, policy *netatmoPolicy) ([]netatmoDiscDevice, error) {
	if g == nil || g.db == nil {
		return nil, ErrDenied
	}
	tx, e := g.db.BeginTx(ctx, nil)
	if e != nil {
		return nil, ErrUnavailable
	}
	defer tx.Rollback()
	ext, e := lockNetatmoDiscovery(ctx, tx, owner, access, policy)
	if e != nil {
		return nil, e
	}
	id, e := boundNetatmoDevice(ctx, tx, owner, access, ext)
	if e != nil {
		return nil, e
	}
	protocol, _ := json.Marshal(map[string]string{"device_number": ext})
	if e = tx.Commit(); e != nil {
		return nil, ErrUnavailable
	}
	return []netatmoDiscDevice{{"Netatmo Weather Station", ext, id != "", string(protocol)}}, nil
}

type netatmoImportResult struct {
	DeviceID string `json:"device_id"`
	Created  bool   `json:"created"`
}

// Scoped candidate only: caller must have passed normal native authorization and
// the same-origin check. No user-provided device name, voucher, model, target,
// tenant, or protocol config is accepted. Existing device ledger remains intact.
// The caller's SQL transaction owns every write including ID reservation and
// default group relation; a repeated user click reconciles the exact row.
func (g *GrantStore) importNetatmoDevice(ctx context.Context, owner OwnerPrincipal, access, external string, policy *netatmoPolicy, sessionStillLive func(context.Context) bool) (netatmoImportResult, error) {
	var result netatmoImportResult
	if g == nil || g.db == nil || sessionStillLive == nil {
		return result, ErrDenied
	}
	tx, e := g.db.BeginTx(ctx, nil)
	if e != nil {
		return result, ErrUnavailable
	}
	defer tx.Rollback()
	ext, e := lockNetatmoDiscovery(ctx, tx, owner, access, policy)
	if e != nil || external != ext || !sessionStillLive(ctx) {
		return result, ErrDenied
	}
	existing, e := boundNetatmoDevice(ctx, tx, owner, access, ext)
	if e != nil {
		return result, e
	}
	if existing != "" {
		if !sessionStillLive(ctx) || !owner.ExpiresAt.After(time.Now()) {
			return result, ErrDenied
		}
		if e = tx.Commit(); e != nil {
			return result, ErrUnavailable
		}
		return netatmoImportResult{existing, false}, nil
	}
	protocol, _ := json.Marshal(map[string]string{"device_number": ext})
	config, name, way := string(protocol), "Netatmo Weather Station", "B"
	t := time.Now().UTC()
	d := &model.Device{ID: uuid.New(), Name: &name, DeviceNumber: netatmoDeviceNumber(owner.TenantID, access, ext), Voucher: `{"username":"` + uuid.New()[:22] + `"}`, TenantID: owner.TenantID, CreatedAt: &t, UpdateAt: &t, AccessWay: &way, ProtocolConfig: &config, ActivateFlag: "active", IsEnabled: "enabled", ServiceAccessID: &access}
	// GORM executes the existing DAL under the very same locked SQL transaction.
	// No second connection or nested implicit commit. Disable SQL logs here.
	orm, e := gorm.Open(postgres.New(postgres.Config{Conn: tx}), &gorm.Config{DisableAutomaticPing: true, SkipDefaultTransaction: true, Logger: logger.Default.LogMode(logger.Silent)})
	if e != nil {
		return result, ErrUnavailable
	}
	if e = dal.CreateDevicesInCallerTransaction(orm.WithContext(ctx), []*model.Device{d}); e != nil {
		return result, ErrUnavailable
	}
	// Mark only a device created by this authorized flow. A legacy or forged
	// generic import is never implicitly trusted by polling/reconnect.
	if _, e = tx.ExecContext(ctx, `INSERT INTO service_access_netatmo_binding(access_id,tenant_id,device_id,external_number) VALUES($1,$2,$3,$4)`, access, owner.TenantID, d.ID, ext); e != nil {
		return result, ErrUnavailable
	}
	if !sessionStillLive(ctx) || !owner.ExpiresAt.After(time.Now()) {
		return result, ErrDenied
	}
	if e = tx.Commit(); e != nil {
		return result, ErrUnavailable
	}
	return netatmoImportResult{d.ID, true}, nil
}
