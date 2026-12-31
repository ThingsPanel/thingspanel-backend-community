package automation

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"encore.app/automation/ports"
	"encore.app/internal/authz"
	"encore.app/l1-access/authn"
	"github.com/ThingsPanel/thingspanel-common-components/pkg/devicecommand"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

// The automation store and broker ledger have separate owners. Only the
// explicitly configured receipt reader may connect to the latter.
var commandReceiptSource = sync.OnceValues(func() (*sql.DB, string) {
	deployment := ports.FromEnv().DeploymentID
	dsn := strings.TrimSpace(os.Getenv("TP_AUTOMATION_COMMAND_RECEIPT_DSN"))
	if dsn == "" {
		return nil, deployment
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		return nil, deployment
	}
	cfg.ConnectTimeout = 2 * time.Second
	cfg.RuntimeParams["default_transaction_read_only"] = "on"
	cfg.RuntimeParams["statement_timeout"] = "2000"
	pool := stdlib.OpenDB(*cfg)
	pool.SetMaxOpenConns(3)
	pool.SetMaxIdleConns(1)
	pool.SetConnMaxIdleTime(time.Minute)
	return pool, deployment
})

// lookupDeviceCommand receives the persisted action from the run verifier.
// It cannot dispatch. The verifier checks rule/run access around this call.
func lookupDeviceCommand(ctx context.Context, req ports.CommandRequest, ref string) (string, string, error) {
	identity := authn.CurrentData()
	if identity == nil || identity.UserID == "" || req.TenantID == "" || identity.TenantID != req.TenantID || req.DeviceID == "" {
		return "", "", devicecommand.ErrDenied
	}
	user := identity.UserID
	authorize := func(ctx context.Context, tenant, device string) (bool, error) {
		actor := authn.CurrentData()
		if actor == nil || actor.UserID != user || actor.TenantID != tenant ||
			!authz.CanDevice(actor, "read", device) ||
			len(actor.AuthorizedDeviceIDs) > 0 && !slices.Contains(actor.AuthorizedDeviceIDs, device) {
			return false, nil
		}
		found, err := (nativeDirectory{}).ByIDs(ctx, tenant, []string{device})
		if err != nil || len(found) != 1 {
			return false, nil
		}
		return found[0].ID == device && found[0].TenantID == tenant, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	db, deployment := commandReceiptSource()
	receipt, err := devicecommand.Lookup(ctx, db, devicecommand.Query{
		DeploymentID: deployment, TenantID: req.TenantID, DeviceID: req.DeviceID,
		Kind: string(req.Kind), Identifier: req.Identifier, Value: req.Value,
		Key: req.IdempotencyKey, Scope: req.ScopeKey, Generation: req.Generation, Ref: ref,
	}, authorize)
	if err != nil && !errors.Is(err, devicecommand.ErrUnavailable) && !errors.Is(err, devicecommand.ErrInvalid) {
		return "", "", err
	}
	if receipt.ID == "" {
		// Even an unknown projection identifies the logical device. Recheck
		// access on missing, malformed and unavailable evidence too.
		if ok, _ := authorize(ctx, req.TenantID, req.DeviceID); !ok || ctx.Err() != nil {
			return "", "", devicecommand.ErrDenied
		}
		return "", devicecommand.StateUnknown, nil
	}
	return receipt.ID, receipt.State, nil
}
