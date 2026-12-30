package plugininstall

// Local review-only shared store. No registration, Engine, Agent or API
// wiring. All effect operations use the real installation row lock first.
import (
	"context"
	"errors"
	"math"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

var ErrEffectGate = errors.New("connector effect gate unavailable or conflicting")

const (
	effectLegacy    = "legacy"
	effectSelected  = "selected"
	effectIdle      = "idle"
	effectReserved  = "reserved"
	effectInFlight  = "inflight"
	effectUncertain = "uncertain"
)

type effectGateRow struct {
	InstallationID string `gorm:"column:installation_id;size:36;primaryKey"`
	Mode           string `gorm:"size:16;not null"`
	Epoch          int64  `gorm:"not null"`
	OperationID    string `gorm:"column:operation_id;size:36;not null"`
	Generation     int64  `gorm:"not null"`
	State          string `gorm:"size:16;not null"`
	Claim          string `gorm:"size:36;not null"`
}

func (effectGateRow) TableName() string { return "plugin_install_effect_gates" }

type EffectClaim struct {
	InstallationID string
	OperationID    string
	Generation     int64
	Epoch          int64
	Claim          string
}

func (g effectGateRow) token() EffectClaim {
	return EffectClaim{g.InstallationID, g.OperationID, g.Generation, g.Epoch, g.Claim}
}
func (g effectGateRow) valid() bool {
	if !canonicalUUID(g.InstallationID) || g.Generation < 0 || g.Epoch < 0 {
		return false
	}
	if g.Mode != effectLegacy && g.Mode != effectSelected {
		return false
	}
	if g.State == effectIdle {
		return g.Mode == effectLegacy && g.OperationID == "" && g.Claim == ""
	}
	return (g.State == effectReserved || g.State == effectInFlight || g.State == effectUncertain) && g.Epoch > 0 && canonicalUUID(g.OperationID) && canonicalUUID(g.Claim)
}

type EffectGateStore struct{ db func() *gorm.DB }

func NewEffectGateStore(db func() *gorm.DB) *EffectGateStore { return &EffectGateStore{db: db} }
func (e *EffectGateStore) tx(ctx context.Context, tenant, id string, fn func(*gorm.DB, Installation) error) error {
	if !canonicalUUID(id) {
		return ErrEffectGate
	}
	return e.db().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		r, err := getSelectionInstallation(tx, tenant, id, true)
		if err != nil {
			return err
		}
		return fn(tx, r)
	})
}
func getEffectGate(tx *gorm.DB, id string) (effectGateRow, error) {
	var g effectGateRow
	if err := tx.Where("installation_id = ?", id).Take(&g).Error; err != nil {
		return g, err
	}
	if !g.valid() {
		return g, ErrEffectGate
	}
	return g, nil
}
func gateCAS(tx *gorm.DB, g, next effectGateRow) error {
	if !g.valid() || !next.valid() || g.InstallationID != next.InstallationID {
		return ErrEffectGate
	}
	res := tx.Model(&effectGateRow{}).Where("installation_id = ? AND mode = ? AND epoch = ? AND operation_id = ? AND generation = ? AND state = ? AND claim = ?", g.InstallationID, g.Mode, g.Epoch, g.OperationID, g.Generation, g.State, g.Claim).
		Updates(map[string]any{"mode": next.Mode, "epoch": next.Epoch, "operation_id": next.OperationID, "generation": next.Generation, "state": next.State, "claim": next.Claim})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return ErrEffectGate
	}
	return nil
}
func noSelectionHistory(tx *gorm.DB, id string) error {
	_, has, err := getSelectionHead(tx, id)
	if err != nil {
		return err
	}
	if has {
		return ErrEffectGate
	}
	var n int64
	if err = tx.Model(&selectionRecord{}).Where("installation_id = ?", id).Count(&n).Error; err != nil {
		return err
	}
	if n != 0 {
		return ErrEffectGate
	}
	return nil
}

// Stage only after all old workers are independently drained/verified.
// This method does not prove drain or never-provisioned history. Its checked
// snapshot refuses any extant lease, in-flight state or selection history.
func (e *EffectGateStore) StageLegacyIdle(ctx context.Context, tenant, id, expectedOp string, gen int64) error {
	return e.tx(ctx, tenant, id, func(tx *gorm.DB, r Installation) error {
		if r.Generation != gen || gen < 0 || r.OpID != expectedOp || r.LeaseOwner != "" || r.LeaseUntil != nil {
			return ErrEffectGate
		}
		switch r.State {
		case StateEnabled, StateInstalled:
			if gen < 1 || r.CatalogVersion == "" {
				return ErrEffectGate
			}
		case StatePendingConfig:
			if gen != 0 || r.OpID != "" {
				return ErrEffectGate
			}
		default:
			return ErrEffectGate
		}
		if err := noSelectionHistory(tx, id); err != nil {
			return err
		}
		return tx.Create(&effectGateRow{InstallationID: id, Mode: effectLegacy, Generation: gen, State: effectIdle}).Error
	})
}

// Read never creates a missing gate. No absence-based selected admission.
func (e *EffectGateStore) Read(ctx context.Context, tenant, id string) (effectGateRow, error) {
	var out effectGateRow
	err := e.tx(ctx, tenant, id, func(tx *gorm.DB, r Installation) error { var err error; out, err = getEffectGate(tx, r.ID); return err })
	if err != nil {
		return effectGateRow{}, err
	}
	return out, nil
}
func (e *EffectGateStore) reserveLegacyUnbound(ctx context.Context, tenant, id, op string, gen, expectedEpoch int64) (EffectClaim, error) {
	var out EffectClaim
	err := e.tx(ctx, tenant, id, func(tx *gorm.DB, r Installation) error {
		g, err := getEffectGate(tx, id)
		if err != nil {
			return err
		}
		if !canonicalUUID(op) || g.Mode != effectLegacy || g.State != effectIdle || g.Epoch != expectedEpoch || g.Epoch == math.MaxInt64 || g.Generation != gen || r.Generation != gen || r.LeaseOwner != "" || r.LeaseUntil != nil {
			return ErrEffectGate
		}
		if err = noSelectionHistory(tx, id); err != nil {
			return err
		}
		next := g
		next.Epoch++
		next.OperationID = op
		next.Claim = uuid.NewString()
		next.State = effectReserved
		if err = gateCAS(tx, g, next); err != nil {
			return err
		}
		out = next.token()
		return nil
	})
	if err != nil {
		return EffectClaim{}, err
	}
	return out, nil
}
func (e *EffectGateStore) changeLegacy(ctx context.Context, tenant string, c EffectClaim, from, to string) error {
	return e.tx(ctx, tenant, c.InstallationID, func(tx *gorm.DB, r Installation) error {
		g, err := getEffectGate(tx, r.ID)
		if err != nil {
			return err
		}
		if g.Mode != effectLegacy || g.State != from || g.token() != c || r.Generation != c.Generation || r.OpID == c.OperationID || r.LeaseOwner != "" || r.LeaseUntil != nil {
			return ErrEffectGate
		}
		if err = noSelectionHistory(tx, r.ID); err != nil {
			return err
		}
		next := g
		next.State = to
		if to == effectIdle {
			next.OperationID = ""
			next.Claim = ""
		}
		return gateCAS(tx, g, next)
	})
}

// Historical unbound store characterization, NOT dispatch authorization.
// Package-private and refuses any authoritative bound operation/lease.
func (e *EffectGateStore) markDispatchUnbound(ctx context.Context, tenant string, c EffectClaim) error {
	return e.changeLegacy(ctx, tenant, c, effectReserved, effectInFlight)
}
func (e *EffectGateStore) abortBeforeDispatchUnbound(ctx context.Context, tenant string, c EffectClaim) error {
	return e.changeLegacy(ctx, tenant, c, effectReserved, effectIdle)
}
func (e *EffectGateStore) markUncertainUnbound(ctx context.Context, tenant string, c EffectClaim) error {
	return e.changeLegacy(ctx, tenant, c, effectInFlight, effectUncertain)
}

// No Complete/Recover API yet. Exact authenticated matching effect receipt
// and generation update must be coordinated before releasing inflight or
// uncertain ownership. A timeout or absent local record is not recovery.

// ReserveSelected is repository admission only, not Agent first reservation
// or positive installation. Existing legacy generation must be explicit.
// Selected mode+pending proof commit together; raw SelectionRepo.beginUnadmitted is
// unregistered draft primitive, not a service admission interface.
func (e *EffectGateStore) ReserveSelected(ctx context.Context, tenant string, in BeginSelection, expectedEpoch int64) (EffectClaim, *DurableSelection, error) {
	var c EffectClaim
	var rec *DurableSelection
	err := e.tx(ctx, tenant, in.InstallationID, func(tx *gorm.DB, r Installation) error {
		g, err := getEffectGate(tx, r.ID)
		if err != nil {
			return err
		}
		if g.Mode != effectLegacy || g.State != effectIdle || g.Epoch != expectedEpoch || g.Epoch == math.MaxInt64 || g.Generation != r.Generation || r.Generation < 1 || r.Generation == math.MaxInt64 || r.CatalogVersion == "" || (r.State != StateEnabled && r.State != StateInstalled) || in.PriorGeneration != r.Generation || in.Generation != r.Generation+1 || r.LeaseOwner != "" || r.LeaseUntil != nil {
			return ErrEffectGate
		}
		if err = noSelectionHistory(tx, r.ID); err != nil {
			return err
		}
		next := g
		next.Mode = effectSelected
		next.State = effectReserved
		next.Epoch++
		next.Generation = in.Generation
		next.OperationID = in.OperationID
		next.Claim = uuid.NewString()
		if err = gateCAS(tx, g, next); err != nil {
			return err
		}
		// Existing verified repository primitive nested in this exact transaction.
		rec, err = NewSelectionRepo(func() *gorm.DB { return tx }).beginUnadmitted(ctx, tenant, in)
		if err != nil {
			return err
		}
		c = next.token()
		return nil
	})
	if err != nil {
		return EffectClaim{}, nil, err
	}
	return c, rec, nil
}
