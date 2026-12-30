package plugininstall

// Review-only CE birth allocation. No registered host/actor verifier,
// deployment, actual Agent admission/identity issuance or runtime caller.
import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	birthReserved               = "reserved"
	birthTombstoned             = "tombstoned"
	stateSelectedBirth          = "selected_reserved"
	stateSelectedBirthTombstone = "selected_tombstone"
)

type firstBirthIntent struct {
	Tenant      string           `json:"tenant"`
	HostID      string           `json:"host_id"`
	HostEpoch   string           `json:"host_epoch"`
	OperationID string           `json:"operation_id"`
	RequestKey  string           `json:"request_key"`
	Selection   SignedEntryProof `json:"selection"`
}

func (i firstBirthIntent) valid() bool {
	return i.Tenant == PlatformTenantID && i.Selection.valid() && strings.TrimSpace(i.Selection.ServiceIdentifier) == i.Selection.ServiceIdentifier &&
		selectionText(i.HostID, 256) && strings.TrimSpace(i.HostID) == i.HostID && selectionText(i.HostEpoch, 128) && strings.TrimSpace(i.HostEpoch) == i.HostEpoch && canonicalUUID(i.OperationID) && reservationKey.MatchString(i.RequestKey)
}

type verifiedFirstBirthContext struct {
	Intent      firstBirthIntent `json:"intent"`
	ActorID     string           `json:"actor_id"`
	ActorTenant string           `json:"actor_tenant"`
	AuthVersion int64            `json:"auth_version"`
	Authority   string           `json:"authority"`
	Delegated   bool             `json:"delegated"`
	NotAfter    time.Time        `json:"not_after"`
	// Independent, authenticated host registration and logical identity lineage
	// allocation references. Neither is manufactured from an empty DB query.
	RegistrationReference string `json:"registration_reference"`
	AllocationReference   string `json:"allocation_reference"`
}
type firstBirthAuthority interface {
	// Future independent trusted verifier must resolve authenticated actor,
	// registered host epoch, signed proof, and external allocation reference.
	// No existing production implementation; never caller JSON or effects.
	ResolveVerifiedFirstBirth(context.Context, *gorm.DB, firstBirthIntent) (verifiedFirstBirthContext, error)
}
type firstBirthRecord struct {
	InstallationID    string                    `json:"installation_id"`
	SelectionID       string                    `json:"selection_id"`
	ProofSHA256       string                    `json:"proof_sha256"`
	GateClaim         string                    `json:"gate_claim"`
	Context           verifiedFirstBirthContext `json:"context"`
	RecordedUnixMilli int64                     `json:"recorded_unix_milli"`
}
type firstBirthRow struct {
	InstallationID      string `gorm:"column:installation_id;size:36;primaryKey"`
	TenantID            string `gorm:"column:tenant_id;size:36;not null;uniqueIndex:uq_first_birth_plugin,priority:1"`
	PluginID            string `gorm:"column:plugin_id;size:64;not null;uniqueIndex:uq_first_birth_plugin,priority:2"`
	ServiceKey          string `gorm:"column:service_key;size:128;not null;unique"`
	OperationID         string `gorm:"column:operation_id;size:36;not null;unique"`
	AllocationReference string `gorm:"column:allocation_reference;size:128;not null;unique"`
	State               string `gorm:"size:16;not null"`
	BirthJSON           string `gorm:"column:birth_json;type:text;not null"`
	BirthSHA256         string `gorm:"column:birth_sha256;size:64;not null"`
	TombstonedUnixMilli int64  `gorm:"not null;default:0"`
}

func (firstBirthRow) TableName() string { return "plugin_install_first_births" }
func (v verifiedFirstBirthContext) valid(i firstBirthIntent, now time.Time) bool {
	return i.valid() && v.Intent == i && v.Authority == "SYS_ADMIN" && !v.Delegated && v.AuthVersion >= 0 && selectionText(v.ActorID, 128) && strings.TrimSpace(v.ActorID) == v.ActorID &&
		!v.NotAfter.IsZero() && now.Before(v.NotAfter) && reservationKey.MatchString(v.RegistrationReference) && reservationKey.MatchString(v.AllocationReference)
}
func verifyFirstBirthActor(tx *gorm.DB, v verifiedFirstBirthContext, now time.Time) error {
	if !v.valid(v.Intent, now) {
		return ErrSelectionConflict
	}
	var account struct{ ID string }
	res := tx.Table("users").Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").Where("id = ? AND status = 'N' AND auth_version = ? AND authority = 'SYS_ADMIN' AND COALESCE(tenant_id,'') = ?", v.ActorID, v.AuthVersion, v.ActorTenant).Take(&account)
	if res.Error != nil || account.ID != v.ActorID {
		return ErrSelectionConflict
	}
	return nil
}
func encodeFirstBirth(b firstBirthRecord) (string, string, error) {
	if !canonicalUUID(b.InstallationID) || !canonicalUUID(b.SelectionID) || !canonicalUUID(b.GateClaim) || b.RecordedUnixMilli <= 0 || !b.Context.valid(b.Context.Intent, time.UnixMilli(b.RecordedUnixMilli)) {
		return "", "", ErrSelectionIntegrity
	}
	_, ph, err := encodeSelectionProof(b.Context.Intent.Selection)
	if err != nil || ph != b.ProofSHA256 {
		return "", "", ErrSelectionIntegrity
	}
	raw, err := json.Marshal(b)
	if err != nil || len(raw) > 16384 {
		return "", "", ErrSelectionIntegrity
	}
	h := sha256.Sum256(raw)
	return string(raw), hex.EncodeToString(h[:]), nil
}

// These checks are rejection conditions only, NOT proof of first history.
// Unique real installation key and durable first-birth keys arbitrate staged
// concurrent writers; all pre-existing runtime/registry writers must be drained.
func checkFirstBirthConflicts(tx *gorm.DB, i firstBirthIntent, v verifiedFirstBirthContext) error {
	var n int64
	for _, q := range []struct {
		table, where string
		args         []any
	}{
		{"plugin_installations", "tenant_id = ? AND lower(plugin_id) = ?", []any{i.Tenant, strings.ToLower(i.Selection.PluginID)}},
		{"plugin_runtime_identities", "lower(plugin_instance) = ? OR lower(service_identifier) = ?", []any{strings.ToLower(i.Selection.PluginID), strings.ToLower(i.Selection.ServiceIdentifier)}},
		{"service_plugins", "lower(service_identifier) = ?", []any{strings.ToLower(i.Selection.ServiceIdentifier)}},
		{"plugin_install_first_births", "(tenant_id = ? AND plugin_id = ?) OR service_key = ? OR operation_id = ? OR allocation_reference = ?", []any{i.Tenant, i.Selection.PluginID, strings.ToLower(i.Selection.ServiceIdentifier), i.OperationID, v.AllocationReference}},
	} {
		if err := tx.Table(q.table).Where(q.where, q.args...).Count(&n).Error; err != nil {
			return err
		}
		if n != 0 {
			return ErrSelectionConflict
		}
	}
	return nil
}

// stageFirstBirth reserves a genuinely new CE UUID only. No assertion about
// absent runtime or permission to issue identity, call Agent or install.
func (r *SelectionRepo) stageFirstBirth(ctx context.Context, a firstBirthAuthority, i firstBirthIntent) (firstBirthRecord, error) {
	var out firstBirthRecord
	if a == nil || !i.valid() {
		return out, ErrSelectionConflict
	}
	err := r.db().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		v, err := a.ResolveVerifiedFirstBirth(ctx, tx, i)
		if err != nil || !v.valid(i, time.Now().UTC()) || ctx.Err() != nil {
			return ErrSelectionConflict
		}
		if err = verifyFirstBirthActor(tx, v, time.Now().UTC()); err != nil {
			return err
		}
		if err = checkFirstBirthConflicts(tx, i, v); err != nil {
			return err
		}
		// Real managed installation unique tenant/plugin row; never re-read
		// concurrent loser as success and never reuse prior IDs or tombstones.
		row := Installation{ID: uuid.NewString(), TenantID: i.Tenant, PluginID: i.Selection.PluginID, State: stateSelectedBirth, Desired: DesiredEnabled, Generation: 0, CatalogVersion: i.Selection.Version, ConfigPublic: "{}", SecretKeys: "[]", OpID: i.OperationID}
		if err = tx.Create(&row).Error; err != nil {
			return err
		}
		rec, err := NewSelectionRepo(func() *gorm.DB { return tx }).beginUnadmitted(ctx, i.Tenant, BeginSelection{InstallationID: row.ID, OperationID: i.OperationID, ExpectedRevision: 0, PriorGeneration: 0, Generation: 1, Proof: i.Selection})
		if err != nil {
			return err
		}
		g := effectGateRow{InstallationID: row.ID, Mode: effectSelected, Epoch: 1, OperationID: i.OperationID, Generation: 1, State: effectReserved, Claim: uuid.NewString()}
		if err = tx.Create(&g).Error; err != nil {
			return err
		}
		b := firstBirthRecord{row.ID, rec.ID, rec.ProofSHA256, g.Claim, v, time.Now().UTC().UnixMilli()}
		raw, hash, err := encodeFirstBirth(b)
		if err != nil {
			return err
		}
		record := firstBirthRow{InstallationID: row.ID, TenantID: i.Tenant, PluginID: i.Selection.PluginID, ServiceKey: strings.ToLower(i.Selection.ServiceIdentifier), OperationID: i.OperationID, AllocationReference: v.AllocationReference, State: birthReserved, BirthJSON: raw, BirthSHA256: hash}
		if err = tx.Create(&record).Error; err != nil {
			return err
		}
		if err = verifyFirstBirthActor(tx, v, time.Now().UTC()); err != nil || ctx.Err() != nil {
			return ErrSelectionConflict
		}
		out = b
		return nil
	})
	if err != nil {
		return firstBirthRecord{}, err
	}
	return out, nil
}
func readFirstBirth(tx *gorm.DB, tenant, id, operation string) (firstBirthRecord, firstBirthRow, error) {
	var b firstBirthRecord
	var stored firstBirthRow
	if tenant != PlatformTenantID || !canonicalUUID(id) || !canonicalUUID(operation) {
		return b, stored, ErrSelectionConflict
	}
	if err := tx.Where("installation_id = ? AND tenant_id = ? AND operation_id = ?", id, tenant, operation).Take(&stored).Error; err != nil {
		return b, stored, err
	}
	if len(stored.BirthJSON) > 16384 || json.Unmarshal([]byte(stored.BirthJSON), &b) != nil {
		return firstBirthRecord{}, stored, ErrSelectionIntegrity
	}
	raw, h, err := encodeFirstBirth(b)
	if err != nil || raw != stored.BirthJSON || h != stored.BirthSHA256 || b.InstallationID != stored.InstallationID || b.Context.Intent.Tenant != stored.TenantID || b.Context.Intent.OperationID != stored.OperationID || b.Context.Intent.Selection.PluginID != stored.PluginID || strings.ToLower(b.Context.Intent.Selection.ServiceIdentifier) != stored.ServiceKey || b.Context.AllocationReference != stored.AllocationReference ||
		!(stored.State == birthReserved && stored.TombstonedUnixMilli == 0 || stored.State == birthTombstoned && stored.TombstonedUnixMilli >= b.RecordedUnixMilli) {
		return firstBirthRecord{}, stored, ErrSelectionIntegrity
	}
	return b, stored, nil
}

// Historical internal read only. Independent caller authorization required;
// birth record is not evidence of absent prior runtime or authority to install.
func (r *SelectionRepo) readFirstBirth(ctx context.Context, tenant, id, operation string) (firstBirthRecord, string, error) {
	var out firstBirthRecord
	var state string
	err := r.db().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		b, s, err := readFirstBirth(tx, tenant, id, operation)
		if err != nil {
			return err
		}
		// Preserve explicit ever-allocated record even if old installation row
		// was lost; never use an orphan record as authorization to create again.
		out = b
		state = s.State
		return nil
	})
	if err != nil {
		return firstBirthRecord{}, "", err
	}
	return out, state, nil
}

// tombstoneFirstBirth is review-only pre-effect cancellation, no production
// caller. Requires independently verified same context, no effects occurred
// (the entire staged prototype performs none). Retains all records forever.
func (r *SelectionRepo) tombstoneFirstBirth(ctx context.Context, a firstBirthAuthority, i firstBirthIntent, id string) error {
	if a == nil || !i.valid() || !canonicalUUID(id) {
		return ErrSelectionConflict
	}
	return r.db().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		row, err := getSelectionInstallation(tx, i.Tenant, id, true)
		if err != nil {
			return err
		}
		g, err := getEffectGate(tx, id)
		if err != nil {
			return err
		}
		b, stored, err := readFirstBirth(tx, i.Tenant, id, i.OperationID)
		if err != nil {
			return err
		}
		if stored.State != birthReserved || b.Context.Intent != i || row.OpID != i.OperationID || row.PluginID != i.Selection.PluginID || row.Generation != 0 || row.State != stateSelectedBirth || row.LeaseOwner != "" || row.LeaseUntil != nil || g.Mode != effectSelected || g.State != effectReserved || g.Epoch != 1 || g.Generation != 1 || g.OperationID != i.OperationID || g.Claim != b.GateClaim {
			return ErrSelectionConflict
		}
		v, err := a.ResolveVerifiedFirstBirth(ctx, tx, i)
		if err != nil || v.Intent != i || v.ActorID != b.Context.ActorID || v.ActorTenant != b.Context.ActorTenant || v.AuthVersion != b.Context.AuthVersion || v.RegistrationReference != b.Context.RegistrationReference || v.AllocationReference != b.Context.AllocationReference {
			return ErrSelectionConflict
		}
		if err = verifyFirstBirthActor(tx, v, time.Now().UTC()); err != nil {
			return err
		}
		rec, err := NewSelectionRepo(func() *gorm.DB { return tx }).CancelPending(ctx, i.Tenant, SelectionCAS{InstallationID: id, SelectionID: b.SelectionID, OperationID: i.OperationID, ExpectedRevision: 1, Generation: 1, ProofSHA256: b.ProofSHA256})
		if err != nil || rec.State != SelectionCancelled {
			return ErrSelectionConflict
		}
		res := tx.Model(&Installation{}).Where("id = ? AND tenant_id = ? AND op_id = ? AND generation = 0 AND state = ? AND lease_owner = '' AND lease_until IS NULL", id, i.Tenant, i.OperationID, stateSelectedBirth).Updates(map[string]any{"state": stateSelectedBirthTombstone, "updated_at": time.Now().UTC()})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrSelectionConflict
		}
		res = tx.Model(&firstBirthRow{}).Where("installation_id = ? AND state = ? AND birth_sha256 = ? AND tombstoned_unix_milli = 0", id, birthReserved, stored.BirthSHA256).Updates(map[string]any{"state": birthTombstoned, "tombstoned_unix_milli": time.Now().UTC().UnixMilli()})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrSelectionConflict
		}
		if ctx.Err() != nil {
			return ErrSelectionConflict
		}
		return verifyFirstBirthActor(tx, v, time.Now().UTC())
	})
}
