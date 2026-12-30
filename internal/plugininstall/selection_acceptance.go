package plugininstall

// Local HOLD: neither authority nor observation transport is implemented by
// stock CE. No production caller or schema registration. This is a checked
// successful-enable transaction, not a transition or runtime authorization.
import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"

	"gorm.io/gorm"
)

const CurrentSelectionObservationCapability = "current-selection-observation-v1"

type CurrentSelectionQuery struct {
	HostID     string           `json:"host_id"`
	Instance   string           `json:"instance"`
	RequestKey string           `json:"request_key"`
	GrantID    string           `json:"grant_id"`
	Generation uint64           `json:"generation"`
	Proof      SignedEntryProof `json:"proof"`
}
type CurrentSelectionObservation struct {
	CurrentSelectionQuery
	ContainerID       string `json:"container_id"`
	PreparationSHA256 string `json:"preparation_sha256"`
	IdentitySHA256    string `json:"identity_sha256"`
}
type CurrentSelectionObserver interface {
	// Contract: authenticated private host-local response; exact negotiated
	// capability and actual current selected ledger. No legacy status fallback.
	ObserveAuthenticatedCurrentSelection(context.Context, CurrentSelectionQuery) (string, CurrentSelectionObservation, error)
}

// The future trusted CE coordinator must authenticate these inputs from
// independent operation/identity/health/registration state, not tenant JSON.
// Scope is the managed platform installation, not a tenant access-point.
type selectedEnableIntent struct {
	Tenant            string                `json:"tenant"`
	Actor             string                `json:"actor"`
	CAS               SelectionCAS          `json:"cas"`
	Query             CurrentSelectionQuery `json:"query"`
	ContainerID       string                `json:"container_id"`
	PreparationSHA256 string                `json:"preparation_sha256"`
}
type selectedEnableAuthorization struct {
	Intent                        selectedEnableIntent
	Authority                     string
	Delegated                     bool
	RegistrationAndHealthVerified bool
	NotAfter                      time.Time
}
type selectedEnableAuthority interface {
	AuthorizeSuccessfulSelectedEnable(context.Context, selectedEnableIntent) (selectedEnableAuthorization, error)
}
type selectedEnableReceipt struct {
	Intent            selectedEnableIntent        `json:"intent"`
	Observation       CurrentSelectionObservation `json:"observation"`
	AcceptedUnixMilli int64                       `json:"accepted_unix_milli"`
}

// Full canonical receipt, not just a digest. Isolated test-only schema.
type selectedEnableRecord struct {
	SelectionID   string `gorm:"column:selection_id;size:36;primaryKey"`
	ReceiptJSON   string `gorm:"column:receipt_json;type:text;not null"`
	ReceiptSHA256 string `gorm:"column:receipt_sha256;size:64;not null"`
}

func (selectedEnableRecord) TableName() string { return "plugin_install_selected_enable_receipts" }
func validPreparationSHA(s string) bool {
	return strings.HasPrefix(s, "sha256:") && selectionHex.MatchString(strings.TrimPrefix(s, "sha256:"))
}
func (i selectedEnableIntent) valid() bool {
	q := i.Query
	return i.Tenant == PlatformTenantID && selectionText(i.Actor, 128) && strings.TrimSpace(i.Actor) == i.Actor && checkSelectionCAS(i.CAS) &&
		q.Proof.valid() && q.Instance == q.Proof.PluginID && q.Generation == uint64(i.CAS.Generation) &&
		selectionText(q.HostID, 256) && strings.TrimSpace(q.HostID) == q.HostID &&
		reservationKey.MatchString(q.RequestKey) && reservationKey.MatchString(q.GrantID) &&
		selectionHex.MatchString(i.ContainerID) && validPreparationSHA(i.PreparationSHA256)
}
func (i selectedEnableIntent) accepts(o CurrentSelectionObservation) bool {
	return i.valid() && o.CurrentSelectionQuery == i.Query && o.ContainerID == i.ContainerID &&
		o.PreparationSHA256 == i.PreparationSHA256 && selectionHex.MatchString(o.IdentitySHA256)
}
func encodeSelectedEnableReceipt(v selectedEnableReceipt) (string, string, error) {
	if !v.Intent.accepts(v.Observation) || v.AcceptedUnixMilli <= 0 {
		return "", "", ErrSelectionIntegrity
	}
	raw, err := json.Marshal(v)
	if err != nil || len(raw) > 16384 {
		return "", "", ErrSelectionIntegrity
	}
	digest := sha256.Sum256(raw)
	return string(raw), hex.EncodeToString(digest[:]), nil
}
func readSelectedEnableReceipt(tx *gorm.DB, rec *DurableSelection, tenant string) (selectedEnableReceipt, error) {
	var row selectedEnableRecord
	var out selectedEnableReceipt
	if err := tx.Where("selection_id = ?", rec.ID).Take(&row).Error; err != nil {
		return out, err
	}
	if len(row.ReceiptJSON) > 16384 || json.Unmarshal([]byte(row.ReceiptJSON), &out) != nil {
		return selectedEnableReceipt{}, ErrSelectionIntegrity
	}
	raw, h, err := encodeSelectedEnableReceipt(out)
	if err != nil || raw != row.ReceiptJSON || h != row.ReceiptSHA256 || h != rec.AppliedReceiptSHA256 || out.Intent.Tenant != tenant || !matchesSelection(rec, out.Intent.CAS) || out.Intent.Query.Proof != rec.Proof {
		return selectedEnableReceipt{}, ErrSelectionIntegrity
	}
	return out, nil
}

// acceptSelectedEnable is deliberately unexported and has no Engine/API
// caller. Only an authenticated coordinator with independently verified actual
// successful registration/health and exact operation may call it. A bounded
// observation occurs under the installation-row lock immediately before CAS.
// No distributed transaction is asserted: Agent state can still change.
func (r *SelectionRepo) acceptSelectedEnable(ctx context.Context, a selectedEnableAuthority, observer CurrentSelectionObserver, i selectedEnableIntent) (selectedEnableReceipt, error) {
	var out selectedEnableReceipt
	if !i.valid() || a == nil || observer == nil {
		return out, ErrSelectionConflict
	}
	auth, err := a.AuthorizeSuccessfulSelectedEnable(ctx, i)
	if err != nil {
		return out, ErrSelectionConflict
	}
	authorized := func(now time.Time) bool {
		return auth.Intent == i && auth.Authority == "SYS_ADMIN" && !auth.Delegated && auth.RegistrationAndHealthVerified &&
			!auth.NotAfter.IsZero() && now.Before(auth.NotAfter)
	}
	if !authorized(time.Now()) {
		return out, ErrSelectionConflict
	}
	err = r.db().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		row, err := getSelectionInstallation(tx, i.Tenant, i.CAS.InstallationID, true)
		if err != nil {
			return err
		}
		rec, err := selectionRecordByID(tx, row, i.CAS.SelectionID)
		if err != nil {
			return err
		}
		if !matchesSelection(rec, i.CAS) || rec.Proof != i.Query.Proof || row.PluginID != i.Query.Instance ||
			row.Generation != rec.Generation || row.OpID != rec.OperationID || row.CatalogVersion != rec.Proof.Version || row.Desired != DesiredEnabled {
			return ErrSelectionConflict
		}
		h, exists, err := getSelectionHead(tx, row.ID)
		if err != nil {
			return err
		}
		if !exists {
			return ErrSelectionIntegrity
		}
		view, err := snapshot(tx, row, h)
		if err != nil {
			return err
		}
		// Exact original operation replay is historical readback, not a new
		// observation or a new acceptance timestamp. No digest-only promotion.
		if rec.State == SelectionActive && row.State == StateEnabled && h.ActiveID == rec.ID && h.PendingID == "" && h.Revision == i.CAS.ExpectedRevision+1 {
			out, err = readSelectedEnableReceipt(tx, rec, i.Tenant)
			if err == nil && out.Intent != i {
				return ErrSelectionConflict
			}
			return err
		}
		if row.State != StateInstalling || rec.State != SelectionPending || h.PendingID != rec.ID || h.Revision != i.CAS.ExpectedRevision {
			return ErrSelectionConflict
		}
		if !authorized(time.Now()) {
			return ErrSelectionConflict
		}
		obsCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		cap, obs, err := observer.ObserveAuthenticatedCurrentSelection(obsCtx, i.Query)
		if err != nil || obsCtx.Err() != nil {
			return ErrAgentSelectionMismatch
		}
		now := time.Now().UTC()
		if cap != CurrentSelectionObservationCapability || !i.accepts(obs) || !authorized(now) {
			return ErrAgentSelectionMismatch
		}
		out = selectedEnableReceipt{i, obs, now.UnixMilli()}
		raw, digest, err := encodeSelectedEnableReceipt(out)
		if err != nil {
			return err
		}
		if err = tx.Create(&selectedEnableRecord{rec.ID, raw, digest}).Error; err != nil {
			return err
		}
		if view.Active != nil {
			// Never infer an authenticated historical receipt from a digest-only record.
			if _, err = readSelectedEnableReceipt(tx, view.Active, i.Tenant); err != nil {
				return ErrSelectionIntegrity
			}
			if err = setSelectionState(tx, view.Active, SelectionActive, SelectionRetired, view.Active.AppliedReceiptSHA256); err != nil {
				return err
			}
		}
		if err = setSelectionState(tx, rec, SelectionPending, SelectionActive, digest); err != nil {
			return err
		}
		if err = headCAS(tx, h, rec.ID, ""); err != nil {
			return err
		}
		updated := tx.Model(&Installation{}).Where("id = ? AND tenant_id = ? AND plugin_id = ? AND generation = ? AND op_id = ? AND catalog_version = ? AND state = ? AND desired = ?", row.ID, i.Tenant, row.PluginID, row.Generation, row.OpID, row.CatalogVersion, StateInstalling, DesiredEnabled).
			Updates(map[string]any{"state": StateEnabled, "health": "ok", "op_step": "", "error_code": "", "op_attempts": 0, "maintained_at": now})
		if updated.Error != nil {
			return updated.Error
		}
		if updated.RowsAffected != 1 {
			return ErrSelectionConflict
		}
		if !authorized(time.Now()) || ctx.Err() != nil {
			return ErrSelectionConflict
		}
		return nil
	})
	if err != nil {
		return selectedEnableReceipt{}, err
	}
	return out, nil
}
