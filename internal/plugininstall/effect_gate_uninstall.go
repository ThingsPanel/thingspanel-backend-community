package plugininstall

// Review-only pre-effect transaction for one concrete existing legacy
// transition. No Engine, API, scheduling, Agent operation or real dispatch.
import (
	"context"
	"math"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

const boundUninstallReserved = "bound_uninstall_reserved"
const boundUninstallInflight = "bound_uninstall_inflight"

// Caller supplies actual previously read row identity and revision. This
// candidate deliberately supports only stable positive-gen enabled/installed
// rows after independently verified old-worker drain and no old lease.
type UninstallReservation struct {
	InstallationID   string
	PriorOperationID string
	PriorGeneration  int64
	PriorState       string
	PriorDesired     string
	PriorUpdatedAt   time.Time
	ExpectedEpoch    int64
	OperationID      string
}

// ReserveBoundUninstall applies the same legacy Uninstall target state,
// but in one transaction paired with the exclusive durable effect gate.
// LeaseOwner is the new claim identity; nil LeaseUntil is a deliberate
// staged sentinel: no expiring legacy reconciler lease, no dispatch yet.
// Old schedulers must not run on this fixture/deployment.
func (e *EffectGateStore) ReserveBoundUninstall(ctx context.Context, tenant string, in UninstallReservation) (EffectClaim, error) {
	var out EffectClaim
	err := e.tx(ctx, tenant, in.InstallationID, func(tx *gorm.DB, r Installation) error {
		g, err := getEffectGate(tx, r.ID)
		if err != nil {
			return err
		}
		if !canonicalUUID(in.OperationID) || in.OperationID == in.PriorOperationID || !canonicalUUID(in.PriorOperationID) || in.PriorUpdatedAt.IsZero() ||
			g.Mode != effectLegacy || g.State != effectIdle || g.Epoch != in.ExpectedEpoch || g.Epoch == math.MaxInt64 || g.Generation != in.PriorGeneration ||
			r.OpID != in.PriorOperationID || r.Generation != in.PriorGeneration || r.Generation < 1 || r.State != in.PriorState || r.Desired != in.PriorDesired || !r.UpdatedAt.Equal(in.PriorUpdatedAt) || r.LeaseOwner != "" || r.LeaseUntil != nil || r.CatalogVersion == "" {
			return ErrEffectGate
		}
		if !(r.State == StateEnabled && r.Desired == DesiredEnabled || r.State == StateInstalled && r.Desired == DesiredDisabled) {
			return ErrEffectGate
		}
		if err = noSelectionHistory(tx, r.ID); err != nil {
			return err
		}
		next := g
		next.Epoch++
		next.OperationID = in.OperationID
		next.Claim = uuid.NewString()
		next.State = effectReserved
		if err = gateCAS(tx, g, next); err != nil {
			return err
		}
		// Exact row predicate, no upsert, no old secret/config mutation.
		res := tx.Model(&Installation{}).Where("id = ? AND tenant_id = ? AND op_id = ? AND generation = ? AND state = ? AND desired = ? AND updated_at = ? AND lease_owner = '' AND lease_until IS NULL", r.ID, tenant, r.OpID, r.Generation, r.State, r.Desired, r.UpdatedAt).
			Updates(map[string]any{"op_id": in.OperationID, "state": StateUninstalling, "desired": DesiredAbsent, "op_step": boundUninstallReserved, "op_attempts": 0, "error_code": "", "lease_owner": next.Claim, "lease_until": nil, "updated_at": time.Now().UTC()})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrEffectGate
		}
		out = next.token()
		return nil
	})
	if err != nil {
		return EffectClaim{}, err
	}
	return out, nil
}

func matchesBoundUninstall(r Installation, c EffectClaim, marker string) bool {
	return r.ID == c.InstallationID && r.OpID == c.OperationID && r.Generation == c.Generation && r.State == StateUninstalling && r.Desired == DesiredAbsent && r.OpStep == marker && r.LeaseOwner == c.Claim && r.LeaseUntil == nil
}

// CheckBoundUninstallDispatch atomically checks authoritative operation,
// state, generation, desired state, staged lease identity/sentinel and gate
// ownership, then marks both before any hypothetical external effect.
// This does NOT execute anything or wire a legacy reconciler.
func (e *EffectGateStore) CheckBoundUninstallDispatch(ctx context.Context, tenant string, c EffectClaim) error {
	return e.tx(ctx, tenant, c.InstallationID, func(tx *gorm.DB, r Installation) error {
		g, err := getEffectGate(tx, r.ID)
		if err != nil {
			return err
		}
		if g.Mode != effectLegacy || g.State != effectReserved || g.token() != c || !matchesBoundUninstall(r, c, boundUninstallReserved) {
			return ErrEffectGate
		}
		if err = noSelectionHistory(tx, r.ID); err != nil {
			return err
		}
		next := g
		next.State = effectInFlight
		if err = gateCAS(tx, g, next); err != nil {
			return err
		}
		res := tx.Model(&Installation{}).Where("id = ? AND tenant_id = ? AND op_id = ? AND generation = ? AND state = ? AND desired = ? AND op_step = ? AND lease_owner = ? AND lease_until IS NULL AND updated_at = ?", r.ID, tenant, c.OperationID, c.Generation, StateUninstalling, DesiredAbsent, boundUninstallReserved, c.Claim, r.UpdatedAt).
			Updates(map[string]any{"op_step": boundUninstallInflight, "updated_at": time.Now().UTC()})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrEffectGate
		}
		return nil
	})
}

// No abort, completion, recovery, scheduler or external effect method for
// this bound operation. The paired nonexpiring gate must remain held until
// an authenticated exact receipt and coordinated runtime exist; losing or
// ambiguous replies are never dispatch authorization.
