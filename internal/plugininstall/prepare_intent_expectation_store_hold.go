package plugininstall

// Review-only durable expectation, not an Agent intent/activation receipt.
// No production authority resolver, caller, migration, dispatch or effect.
import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"project/internal/pluginidentity"
)

var prepareIdentityRecordID = regexp.MustCompile("^pri_[0-9a-f]{16}$")

type prepareExpectationKey struct {
	Tenant string       `json:"tenant"`
	CAS    SelectionCAS `json:"cas"`
}

// Future resolver MUST obtain this from independently authenticated operation
// history, host registration/epoch, prior reservation receipt and prepared
// authoritative identity/config context. No tenant JSON or returned readback
// digest. Authority hash format is not yet implemented; no local invention.
type verifiedPrepareExpectationContext struct {
	Key                    prepareExpectationKey      `json:"key"`
	ActorID                string                     `json:"actor_id"`
	ActorTenant            string                     `json:"actor_tenant"`
	AuthVersion            int64                      `json:"auth_version"`
	Authority              string                     `json:"authority"`
	Delegated              bool                       `json:"delegated"`
	NotAfter               time.Time                  `json:"not_after"`
	HostEpoch              string                     `json:"host_epoch"`
	RegisteredHostID       string                     `json:"registered_host_id"`
	OperationRequestKey    string                     `json:"operation_request_key"`
	PriorReservation       SelectedReservationReceipt `json:"prior_reservation"`
	PreparationSHA256      string                     `json:"preparation_sha256"`
	IdentityRecordID       string                     `json:"identity_record_id"`
	AuthorityContextSHA256 string                     `json:"authority_context_sha256"`
}
type prepareExpectationAuthority interface {
	// No implementation in production. Resolve authenticated stored context
	// using this transaction; never call Agent or perform an external effect.
	ResolveVerifiedPrepareExpectation(context.Context, *gorm.DB, prepareExpectationKey) (verifiedPrepareExpectationContext, error)
}
type storedPrepareExpectation struct {
	Key                   prepareExpectationKey             `json:"key"`
	Context               verifiedPrepareExpectationContext `json:"context"`
	GateEpoch             int64                             `json:"gate_epoch"`
	GateClaim             string                            `json:"gate_claim"`
	ExpectedRequest       PrepareIntentReadbackRequest      `json:"expected_request"`
	OldIdentitySHA256     string                            `json:"old_identity_sha256"`
	ExpectedReceiptSHA256 string                            `json:"expected_receipt_sha256"`
	RecordedUnixMilli     int64                             `json:"recorded_unix_milli"`
}

func (s storedPrepareExpectation) expected() ExpectedPrepareIntentReadback {
	return ExpectedPrepareIntentReadback{s.ExpectedRequest, s.OldIdentitySHA256, s.ExpectedReceiptSHA256}
}

type prepareExpectationRow struct {
	SelectionID       string `gorm:"column:selection_id;size:36;primaryKey"`
	InstallationID    string `gorm:"column:installation_id;size:36;not null;uniqueIndex:uq_prepare_expectation_op,priority:1"`
	OperationID       string `gorm:"column:operation_id;size:36;not null;uniqueIndex:uq_prepare_expectation_op,priority:2"`
	ExpectationJSON   string `gorm:"column:expectation_json;type:text;not null"`
	ExpectationSHA256 string `gorm:"column:expectation_sha256;size:64;not null"`
}

func (prepareExpectationRow) TableName() string { return "plugin_install_prepare_intent_expectations" }
func encodePrepareExpectation(s storedPrepareExpectation) (string, string, error) {
	if s.Key != s.Context.Key || !checkSelectionCAS(s.Key.CAS) || s.Key.Tenant != PlatformTenantID || s.RecordedUnixMilli <= 0 || s.GateEpoch <= 0 || !canonicalUUID(s.GateClaim) {
		return "", "", ErrSelectionIntegrity
	}
	if s.ExpectedRequest.Reservation != s.Context.PriorReservation.Request || s.ExpectedRequest.PreparationSHA256 != s.Context.PreparationSHA256 || s.ExpectedRequest.IdentityRecordID != s.Context.IdentityRecordID || s.ExpectedRequest.AuthorityContextSHA256 != s.Context.AuthorityContextSHA256 || s.OldIdentitySHA256 != s.Context.PriorReservation.OldIdentitySHA256 {
		return "", "", ErrSelectionIntegrity
	}
	if _, ok := s.expected().expected(); !ok {
		return "", "", ErrSelectionIntegrity
	}
	recorded := time.UnixMilli(s.RecordedUnixMilli)
	if s.Context.Authority != "SYS_ADMIN" || s.Context.Delegated || s.Context.AuthVersion < 0 || !selectionText(s.Context.ActorID, 128) || strings.TrimSpace(s.Context.ActorID) != s.Context.ActorID || !selectionText(s.Context.HostEpoch, 128) || strings.TrimSpace(s.Context.HostEpoch) != s.Context.HostEpoch || !prepareIdentityRecordID.MatchString(s.Context.IdentityRecordID) || !recorded.Before(s.Context.NotAfter) || !s.Context.PriorReservation.valid(s.ExpectedRequest.Reservation, recorded.Unix(), false) || s.Context.RegisteredHostID != s.ExpectedRequest.Reservation.HostID || s.Context.OperationRequestKey != s.ExpectedRequest.Reservation.RequestKey {
		return "", "", ErrSelectionIntegrity
	}
	b, err := json.Marshal(s)
	if err != nil || len(b) > 16384 {
		return "", "", ErrSelectionIntegrity
	}
	h := sha256.Sum256(b)
	return string(b), hex.EncodeToString(h[:]), nil
}
func verifyPrepareExpectationContext(tx *gorm.DB, r Installation, p *DurableSelection, k prepareExpectationKey, v verifiedPrepareExpectationContext, now time.Time) error {
	if v.Key != k || v.Authority != "SYS_ADMIN" || v.Delegated || v.AuthVersion < 0 || !selectionText(v.ActorID, 128) || strings.TrimSpace(v.ActorID) != v.ActorID || !selectionText(v.HostEpoch, 128) || strings.TrimSpace(v.HostEpoch) != v.HostEpoch || v.NotAfter.IsZero() || !now.Before(v.NotAfter) || !prepareIdentityRecordID.MatchString(v.IdentityRecordID) {
		return ErrSelectionConflict
	}
	q := v.PriorReservation.Request
	if q.HostID != v.RegisteredHostID || q.RequestKey != v.OperationRequestKey || q.OperationID != p.OperationID || q.Selection != p.Proof || q.Instance != r.PluginID || q.OldGeneration != uint64(p.PriorGeneration) || q.TargetGeneration != uint64(p.Generation) || !v.PriorReservation.valid(q, now.Unix(), false) {
		return ErrSelectionConflict
	}
	// Recheck actual current platform account, not caller-supplied role/hash.
	var count int64
	// Lock the actual user row (not an aggregate) against concurrent role change.
	var owner struct{ ID string }
	res := tx.Table("users").Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").Where("id = ? AND status = 'N' AND auth_version = ? AND authority = 'SYS_ADMIN' AND COALESCE(tenant_id,'') = ?", v.ActorID, v.AuthVersion, v.ActorTenant).Take(&owner)
	if res.Error != nil || owner.ID != v.ActorID {
		return ErrSelectionConflict
	}
	var identity pluginidentity.Record
	// No stored secret hash read or used as Agent old-runtime identity hash.
	res = tx.Model(&pluginidentity.Record{}).Clauses(clause.Locking{Strength: "UPDATE"}).Select("instance_id", "plugin_instance", "service_identifier", "tenant_id", "generation", "created_at", "expires_at", "revoked_at").
		Where("instance_id = ? AND tenant_id = ? AND plugin_instance = ? AND service_identifier = ? AND generation = ? AND revoked_at IS NULL AND expires_at > ?", v.IdentityRecordID, k.Tenant, r.PluginID, p.Proof.ServiceIdentifier, p.Generation, now).Take(&identity)
	if res.Error != nil || identity.InstanceID != v.IdentityRecordID || identity.CreatedAt.IsZero() || identity.CreatedAt.After(now) {
		return ErrSelectionConflict
	}
	if err := tx.Model(&pluginidentity.Record{}).Where("tenant_id = ? AND plugin_instance = ? AND generation > ?", k.Tenant, r.PluginID, p.Generation).Count(&count).Error; err != nil || count != 0 {
		return ErrSelectionConflict
	}
	return nil
}

// Stage only when real independently authenticated context is available.
// Caller supplies key/CAS only, not a proposed receipt or authority hash.
func (r *SelectionRepo) stagePrepareExpectation(ctx context.Context, a prepareExpectationAuthority, k prepareExpectationKey) (storedPrepareExpectation, error) {
	var out storedPrepareExpectation
	if a == nil || k.Tenant != PlatformTenantID || !checkSelectionCAS(k.CAS) {
		return out, ErrSelectionConflict
	}
	err := r.db().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		row, err := getSelectionInstallation(tx, k.Tenant, k.CAS.InstallationID, true)
		if err != nil {
			return err
		}
		g, err := getEffectGate(tx, row.ID)
		if err != nil {
			return err
		}
		h, exists, err := getSelectionHead(tx, row.ID)
		if err != nil {
			return err
		}
		if !exists {
			return ErrSelectionConflict
		}
		view, err := snapshot(tx, row, h)
		if err != nil {
			return err
		}
		p := view.Pending
		if p == nil || p.State != SelectionPending || h.Revision != k.CAS.ExpectedRevision || !matchesSelection(p, k.CAS) || p.PriorGeneration <= 0 || p.Generation-p.PriorGeneration != 1 ||
			row.OpID != p.OperationID || row.Generation != p.Generation || row.State != StateInstalling || row.Desired != DesiredEnabled || row.CatalogVersion != p.Proof.Version ||
			g.Mode != effectSelected || g.State != effectReserved || g.OperationID != p.OperationID || g.Generation != p.Generation {
			return ErrSelectionConflict
		}
		// Resolver is an explicit trust boundary. No concrete implementation until
		// real actor/host/preparation/identity/authority history has been persisted.
		v, err := a.ResolveVerifiedPrepareExpectation(ctx, tx, k)
		if err != nil || ctx.Err() != nil {
			return ErrSelectionConflict
		}
		now := time.Now().UTC()
		if err = verifyPrepareExpectationContext(tx, row, p, k, v, now); err != nil {
			return err
		}
		q := PrepareIntentReadbackRequest{v.PriorReservation.Request, "prepare", v.PreparationSHA256, v.IdentityRecordID, v.AuthorityContextSHA256}
		receipt := PrepareIntentReadbackReceipt{q, "intent-only", v.PriorReservation.OldIdentitySHA256, prepareIntentName(q.Reservation), ""}
		receipt.ReceiptSHA256 = receipt.digest()
		s := storedPrepareExpectation{k, v, g.Epoch, g.Claim, q, receipt.OldIdentitySHA256, receipt.ReceiptSHA256, now.UnixMilli()}
		raw, hash, err := encodePrepareExpectation(s)
		if err != nil {
			return err
		}
		// Immutable one-per-selection insert; no upsert or silent retry. If
		// commit reply lost use separately authorized exact historical read.
		if err = tx.Create(&prepareExpectationRow{p.ID, row.ID, p.OperationID, raw, hash}).Error; err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ErrSelectionConflict
		}
		// Check actual row-bound authority and all deadlines again before commit.
		if err = verifyPrepareExpectationContext(tx, row, p, k, v, time.Now().UTC()); err != nil {
			return err
		}
		out = s
		return nil
	})
	if err != nil {
		return storedPrepareExpectation{}, err
	}
	return out, nil
}

// Internal historical read. Caller must separately authorize read itself.
// Exact original operation/CAS only; not a current pending/actor permission.
func (r *SelectionRepo) readPrepareExpectation(ctx context.Context, k prepareExpectationKey) (storedPrepareExpectation, error) {
	var out storedPrepareExpectation
	if k.Tenant != PlatformTenantID || !checkSelectionCAS(k.CAS) {
		return out, ErrSelectionConflict
	}
	err := r.db().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		row, err := getSelectionInstallation(tx, k.Tenant, k.CAS.InstallationID, false)
		if err != nil {
			return err
		}
		p, err := selectionRecordByID(tx, row, k.CAS.SelectionID)
		if err != nil {
			return err
		}
		if !matchesSelection(p, k.CAS) {
			return ErrSelectionConflict
		}
		var record prepareExpectationRow
		if err = tx.Where("selection_id = ? AND installation_id = ? AND operation_id = ?", p.ID, row.ID, p.OperationID).Take(&record).Error; err != nil {
			return err
		}
		if len(record.ExpectationJSON) > 16384 || json.Unmarshal([]byte(record.ExpectationJSON), &out) != nil {
			return ErrSelectionIntegrity
		}
		raw, h, err := encodePrepareExpectation(out)
		if err != nil || raw != record.ExpectationJSON || h != record.ExpectationSHA256 || out.Key != k || out.ExpectedRequest.Reservation.Selection != p.Proof || out.ExpectedRequest.Reservation.OperationID != p.OperationID || out.ExpectedRequest.Reservation.OldGeneration != uint64(p.PriorGeneration) || out.ExpectedRequest.Reservation.TargetGeneration != uint64(p.Generation) {
			return ErrSelectionIntegrity
		}
		return nil
	})
	if err != nil {
		return storedPrepareExpectation{}, err
	}
	return out, nil
}
