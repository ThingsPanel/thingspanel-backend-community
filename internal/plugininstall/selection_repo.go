package plugininstall

// Durable immutable selection records, independent of the legacy install
// engine. No migration or AutoMigrate is registered by this package. A future
// coordinated owner change must explicitly provision both additive tables and
// integrate Agent reservation/verified receipt orchestration before use.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrSelectionConflict  = errors.New("connector selection operation or generation conflict")
	ErrSelectionIntegrity = errors.New("connector selection record integrity failure")
)

const (
	SelectionPending   = "pending"
	SelectionActive    = "active"
	SelectionRetired   = "retired"
	SelectionCancelled = "cancelled"
)

// The head carries the only active and pending pointers. A portable CAS on
// its revision avoids dialect-specific partial unique indexes. No legacy
// installation field is added, written or inferred by this repository.
type selectionHead struct {
	InstallationID string `gorm:"column:installation_id;size:36;primaryKey"`
	Revision       int64  `gorm:"column:revision;not null"`
	ActiveID       string `gorm:"column:active_id;size:36;not null;default:''"`
	PendingID      string `gorm:"column:pending_id;size:36;not null;default:''"`
}

func (selectionHead) TableName() string { return "plugin_install_selection_heads" }

// Proof and operation/generation identity are immutable from creation.
// State and applied receipt digest are changed only by explicit CAS methods.
// No site config, secret/token or private image reference belongs here.
type selectionRecord struct {
	ID                   string    `gorm:"column:id;size:36;primaryKey"`
	InstallationID       string    `gorm:"column:installation_id;size:36;not null;uniqueIndex:uq_plugin_selection_op,priority:1;uniqueIndex:uq_plugin_selection_gen,priority:1"`
	OperationID          string    `gorm:"column:operation_id;size:36;not null;uniqueIndex:uq_plugin_selection_op,priority:2"`
	PriorGeneration      int64     `gorm:"column:prior_generation;not null"`
	Generation           int64     `gorm:"column:generation;not null;uniqueIndex:uq_plugin_selection_gen,priority:2"`
	ProofJSON            string    `gorm:"column:proof_json;type:text;not null"`
	ProofSHA256          string    `gorm:"column:proof_sha256;size:64;not null"`
	State                string    `gorm:"column:state;size:16;not null"`
	AppliedReceiptSHA256 string    `gorm:"column:applied_receipt_sha256;size:64;not null;default:''"`
	CreatedAt            time.Time `gorm:"column:created_at;not null"`
	UpdatedAt            time.Time `gorm:"column:updated_at;not null"`
}

func (selectionRecord) TableName() string { return "plugin_install_selections" }

// DurableSelection is a validated readback, not evidence of a live runtime.
// AppliedReceiptSHA256 records a future trusted orchestration receipt; this
// repository does not verify such receipts against Agent or Docker.
type DurableSelection struct {
	ID                   string
	InstallationID       string
	OperationID          string
	PriorGeneration      int64
	Generation           int64
	Proof                SignedEntryProof
	ProofSHA256          string
	State                string
	AppliedReceiptSHA256 string
	CreatedAt            time.Time
	UpdatedAt            time.Time
}

type SelectionSnapshot struct {
	Revision               int64
	InstallationGeneration int64
	Active                 *DurableSelection // last committed selection, not inferred running state
	Pending                *DurableSelection
}

type BeginSelection struct {
	InstallationID   string
	OperationID      string
	ExpectedRevision int64
	PriorGeneration  int64
	Generation       int64
	Proof            SignedEntryProof
}

type SelectionCAS struct {
	InstallationID   string
	SelectionID      string
	OperationID      string
	ExpectedRevision int64
	Generation       int64
	ProofSHA256      string
}

// SelectionRepo is independent of Repo/Engine. Construction performs no DB
// action. Its two tables must already exist in an explicitly provisioned DB.
type SelectionRepo struct{ db func() *gorm.DB }

func NewSelectionRepo(db func() *gorm.DB) *SelectionRepo { return &SelectionRepo{db: db} }

func canonicalUUID(s string) bool {
	u, err := uuid.Parse(s)
	return err == nil && u.String() == s && u != uuid.Nil
}
func encodeSelectionProof(p SignedEntryProof) (string, string, error) {
	if !p.valid() {
		return "", "", ErrSelectionIntegrity
	}
	b, err := json.Marshal(p)
	if err != nil {
		return "", "", ErrSelectionIntegrity
	}
	h := sha256.Sum256(b)
	return string(b), hex.EncodeToString(h[:]), nil
}
func (r selectionRecord) checked(row Installation) (*DurableSelection, error) {
	if !canonicalUUID(r.ID) || !canonicalUUID(r.InstallationID) || !canonicalUUID(r.OperationID) ||
		r.InstallationID != row.ID || r.PriorGeneration < 0 || r.Generation <= r.PriorGeneration || len(r.ProofJSON) > 4096 || r.CreatedAt.IsZero() || r.UpdatedAt.Before(r.CreatedAt) {
		return nil, ErrSelectionIntegrity
	}
	var p SignedEntryProof
	if json.Unmarshal([]byte(r.ProofJSON), &p) != nil {
		return nil, ErrSelectionIntegrity
	}
	raw, hash, err := encodeSelectionProof(p)
	if err != nil || raw != r.ProofJSON || hash != r.ProofSHA256 || p.PluginID != row.PluginID {
		return nil, ErrSelectionIntegrity
	}
	switch r.State {
	case SelectionPending, SelectionCancelled:
		if r.AppliedReceiptSHA256 != "" {
			return nil, ErrSelectionIntegrity
		}
	case SelectionActive, SelectionRetired:
		if !selectionHex.MatchString(r.AppliedReceiptSHA256) {
			return nil, ErrSelectionIntegrity
		}
	default:
		return nil, ErrSelectionIntegrity
	}
	return &DurableSelection{r.ID, r.InstallationID, r.OperationID, r.PriorGeneration, r.Generation, p, r.ProofSHA256, r.State, r.AppliedReceiptSHA256, r.CreatedAt, r.UpdatedAt}, nil
}
func getSelectionInstallation(tx *gorm.DB, tenant, id string, lock bool) (Installation, error) {
	var row Installation
	q := tx.Where("id = ? AND tenant_id = ?", id, tenant)
	if lock {
		q = q.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	err := q.Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return row, ErrNotFound
	}
	return row, err
}
func getSelectionHead(tx *gorm.DB, id string) (selectionHead, bool, error) {
	var h selectionHead
	err := tx.Where("installation_id = ?", id).Take(&h).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return selectionHead{InstallationID: id}, false, nil
	}
	if err == nil && (h.Revision < 0 || h.ActiveID != "" && h.ActiveID == h.PendingID) {
		return h, false, ErrSelectionIntegrity
	}
	return h, err == nil, err
}
func selectionRecordByID(tx *gorm.DB, row Installation, id string) (*DurableSelection, error) {
	var r selectionRecord
	err := tx.Where("id = ? AND installation_id = ?", id, row.ID).Take(&r).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrSelectionIntegrity
	}
	if err != nil {
		return nil, err
	}
	return r.checked(row)
}
func selectionRecordByOp(tx *gorm.DB, row Installation, op string) (*DurableSelection, error) {
	var r selectionRecord
	err := tx.Where("installation_id = ? AND operation_id = ?", row.ID, op).Take(&r).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return r.checked(row)
}
func snapshot(tx *gorm.DB, row Installation, h selectionHead) (SelectionSnapshot, error) {
	out := SelectionSnapshot{Revision: h.Revision, InstallationGeneration: row.Generation}
	if h.ActiveID != "" {
		p, err := selectionRecordByID(tx, row, h.ActiveID)
		if err != nil {
			return out, err
		}
		if p.State != SelectionActive {
			return out, ErrSelectionIntegrity
		}
		out.Active = p
	}
	if h.PendingID != "" {
		p, err := selectionRecordByID(tx, row, h.PendingID)
		if err != nil {
			return out, err
		}
		if p.State != SelectionPending {
			return out, ErrSelectionIntegrity
		}
		out.Pending = p
	}
	// During a separately orchestrated transition the actual installation
	// generation may be either the old prior or the proposed generation.
	// The active reference remains the last committed selection, not a
	// claim that its container is still running.
	if out.Pending != nil {
		if out.Active != nil && out.Active.Generation != out.Pending.PriorGeneration {
			return out, ErrSelectionIntegrity
		}
		if row.Generation != out.Pending.PriorGeneration && row.Generation != out.Pending.Generation {
			return out, ErrSelectionConflict
		}
	} else if out.Active != nil && row.Generation != out.Active.Generation {
		return out, ErrSelectionConflict
	}
	return out, nil
}
func (r *SelectionRepo) Read(ctx context.Context, tenant, id string) (SelectionSnapshot, error) {
	var out SelectionSnapshot
	if !canonicalUUID(id) {
		return out, ErrSelectionConflict
	}
	err := r.db().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		row, err := getSelectionInstallation(tx, tenant, id, false)
		if err != nil {
			return err
		}
		h, _, err := getSelectionHead(tx, id)
		if err != nil {
			return err
		}
		out, err = snapshot(tx, row, h)
		return err
	})
	if err != nil {
		return SelectionSnapshot{}, err
	}
	return out, nil
}
func (r *SelectionRepo) ReadOperation(ctx context.Context, tenant, id, op string) (*DurableSelection, error) {
	if !canonicalUUID(id) || !canonicalUUID(op) {
		return nil, ErrSelectionConflict
	}
	var out *DurableSelection
	err := r.db().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		row, err := getSelectionInstallation(tx, tenant, id, false)
		if err != nil {
			return err
		}
		out, err = selectionRecordByOp(tx, row, op)
		if err != nil {
			return err
		}
		if out == nil {
			return ErrNotFound
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// headCAS changes only the pointer row, never the legacy installation. The
// caller holds the installation row lock and verifies the generation. The
// exact revision and both old pointers must still match.
func headCAS(tx *gorm.DB, h selectionHead, active, pending string) error {
	if h.Revision == math.MaxInt64 {
		return ErrSelectionConflict
	}
	res := tx.Model(&selectionHead{}).Where("installation_id = ? AND revision = ? AND active_id = ? AND pending_id = ?", h.InstallationID, h.Revision, h.ActiveID, h.PendingID).
		Updates(map[string]any{"revision": h.Revision + 1, "active_id": active, "pending_id": pending})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return ErrSelectionConflict
	}
	return nil
}
// beginUnadmitted is a repository primitive, not an admission interface.
// Only the checked effect-gate store may invoke it outside isolated tests.
func (r *SelectionRepo) beginUnadmitted(ctx context.Context, tenant string, in BeginSelection) (*DurableSelection, error) {
	if !canonicalUUID(in.InstallationID) || !canonicalUUID(in.OperationID) || in.ExpectedRevision < 0 || in.PriorGeneration < 0 || in.Generation <= in.PriorGeneration {
		return nil, ErrSelectionConflict
	}
	raw, hash, err := encodeSelectionProof(in.Proof)
	if err != nil {
		return nil, err
	}
	var out *DurableSelection
	err = r.db().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		row, err := getSelectionInstallation(tx, tenant, in.InstallationID, true)
		if err != nil {
			return err
		}
		if row.PluginID != in.Proof.PluginID {
			return ErrSelectionConflict
		}
		// Exact operation replay is read-only, even after terminal state or
		// generation change. A different proof or generation is a conflict.
		old, err := selectionRecordByOp(tx, row, in.OperationID)
		if err != nil {
			return err
		}
		if old != nil {
			if old.ProofSHA256 != hash || old.Proof != in.Proof || old.Generation != in.Generation || old.PriorGeneration != in.PriorGeneration {
				return ErrSelectionConflict
			}
			h, exists, err := getSelectionHead(tx, row.ID)
			if err != nil {
				return err
			}
			if !exists {
				return ErrSelectionIntegrity
			}
			if _, err = snapshot(tx, row, h); err != nil {
				return err
			}
			if old.State == SelectionPending && h.PendingID != old.ID || old.State == SelectionActive && h.ActiveID != old.ID ||
				(old.State == SelectionCancelled || old.State == SelectionRetired) && (h.PendingID == old.ID || h.ActiveID == old.ID) {
				return ErrSelectionIntegrity
			}
			out = old
			return nil
		}
		if row.Generation != in.PriorGeneration {
			return ErrSelectionConflict
		}
		h, exists, err := getSelectionHead(tx, row.ID)
		if err != nil {
			return err
		}
		if h.Revision != in.ExpectedRevision || h.PendingID != "" {
			return ErrSelectionConflict
		}
		if _, err = snapshot(tx, row, h); err != nil {
			return err
		}
		if !exists {
			// Legacy installations receive an empty head only on first
			// explicit selection; no historical active pin is fabricated.
			if err = tx.Create(&h).Error; err != nil {
				return err
			}
		}
		var prior selectionRecord
		e := tx.Where("installation_id = ? AND generation = ?", row.ID, in.Generation).Take(&prior).Error
		if e == nil {
			return ErrSelectionConflict
		}
		if !errors.Is(e, gorm.ErrRecordNotFound) {
			return e
		}
		rec := selectionRecord{ID: uuid.NewString(), InstallationID: row.ID, OperationID: in.OperationID, PriorGeneration: in.PriorGeneration, Generation: in.Generation, ProofJSON: raw, ProofSHA256: hash, State: SelectionPending}
		if err = tx.Create(&rec).Error; err != nil {
			return err
		}
		if err = headCAS(tx, h, h.ActiveID, rec.ID); err != nil {
			return err
		}
		out, err = rec.checked(row)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
func checkSelectionCAS(in SelectionCAS) bool {
	return canonicalUUID(in.InstallationID) && canonicalUUID(in.SelectionID) && canonicalUUID(in.OperationID) && in.ExpectedRevision >= 0 && in.Generation > 0 && selectionHex.MatchString(in.ProofSHA256)
}
func matchesSelection(r *DurableSelection, in SelectionCAS) bool {
	return r.ID == in.SelectionID && r.InstallationID == in.InstallationID && r.OperationID == in.OperationID && r.Generation == in.Generation && r.ProofSHA256 == in.ProofSHA256
}
func setSelectionState(tx *gorm.DB, r *DurableSelection, from, to, receipt string) error {
	res := tx.Model(&selectionRecord{}).Where("id = ? AND installation_id = ? AND operation_id = ? AND generation = ? AND proof_sha256 = ? AND state = ?", r.ID, r.InstallationID, r.OperationID, r.Generation, r.ProofSHA256, from).
		Updates(map[string]any{"state": to, "applied_receipt_sha256": receipt})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return ErrSelectionConflict
	}
	return nil
}

// CommitConfirmed is a metadata promotion for a future trusted orchestrator
// AFTER independent Agent receipt verification and actual enabled generation
// readback. It does not verify that receipt, modify the installation, issue an
// identity or authorize a container. No existing engine/API calls it.
func (r *SelectionRepo) CommitConfirmed(ctx context.Context, tenant string, in SelectionCAS, appliedReceiptSHA256 string) (*DurableSelection, error) {
	if !checkSelectionCAS(in) || !selectionHex.MatchString(appliedReceiptSHA256) {
		return nil, ErrSelectionConflict
	}
	var out *DurableSelection
	err := r.db().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		row, err := getSelectionInstallation(tx, tenant, in.InstallationID, true)
		if err != nil {
			return err
		}
		rec, err := selectionRecordByID(tx, row, in.SelectionID)
		if err != nil {
			return err
		}
		if !matchesSelection(rec, in) {
			return ErrSelectionConflict
		}
		h, exists, err := getSelectionHead(tx, row.ID)
		if err != nil {
			return err
		}
		if !exists {
			return ErrSelectionIntegrity
		}
		if row.Generation != rec.Generation || row.OpID != rec.OperationID || row.CatalogVersion != rec.Proof.Version || row.State != StateEnabled {
			return ErrSelectionConflict
		}
		if rec.State == SelectionActive && h.ActiveID == rec.ID {
			if _, err = snapshot(tx, row, h); err != nil {
				return err
			}
			if rec.AppliedReceiptSHA256 != appliedReceiptSHA256 {
				return ErrSelectionConflict
			}
			out = rec
			return nil
		}
		if h.Revision != in.ExpectedRevision || h.PendingID != rec.ID || rec.State != SelectionPending {
			return ErrSelectionConflict
		}
		view, err := snapshot(tx, row, h)
		if err != nil {
			return err
		}
		if view.Active != nil {
			if err = setSelectionState(tx, view.Active, SelectionActive, SelectionRetired, view.Active.AppliedReceiptSHA256); err != nil {
				return err
			}
		}
		if err = setSelectionState(tx, rec, SelectionPending, SelectionActive, appliedReceiptSHA256); err != nil {
			return err
		}
		if err = headCAS(tx, h, rec.ID, ""); err != nil {
			return err
		}
		out, err = selectionRecordByID(tx, row, rec.ID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// CancelPending cannot cancel after the actual installation generation moves;
// the future transition/recovery protocol must resolve that situation. It
// never clears an active pin, touches secrets or changes a running row.
func (r *SelectionRepo) CancelPending(ctx context.Context, tenant string, in SelectionCAS) (*DurableSelection, error) {
	if !checkSelectionCAS(in) {
		return nil, ErrSelectionConflict
	}
	var out *DurableSelection
	err := r.db().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		row, err := getSelectionInstallation(tx, tenant, in.InstallationID, true)
		if err != nil {
			return err
		}
		rec, err := selectionRecordByID(tx, row, in.SelectionID)
		if err != nil {
			return err
		}
		if !matchesSelection(rec, in) {
			return ErrSelectionConflict
		}
		h, exists, err := getSelectionHead(tx, row.ID)
		if err != nil {
			return err
		}
		if !exists {
			return ErrSelectionIntegrity
		}
		if rec.State == SelectionCancelled {
			if h.PendingID == rec.ID || h.ActiveID == rec.ID {
				return ErrSelectionIntegrity
			}
			if _, err = snapshot(tx, row, h); err != nil {
				return err
			}
			out = rec
			return nil
		}
		if row.Generation != rec.PriorGeneration || h.Revision != in.ExpectedRevision || h.PendingID != rec.ID || rec.State != SelectionPending {
			return ErrSelectionConflict
		}
		if _, err = snapshot(tx, row, h); err != nil {
			return err
		}
		if err = setSelectionState(tx, rec, SelectionPending, SelectionCancelled, ""); err != nil {
			return err
		}
		if err = headCAS(tx, h, h.ActiveID, ""); err != nil {
			return err
		}
		out, err = selectionRecordByID(tx, row, rec.ID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
