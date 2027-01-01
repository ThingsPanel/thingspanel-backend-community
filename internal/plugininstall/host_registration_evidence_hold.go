package plugininstall

// Staged CE host-registration evidence only. No deployed host authority,
// Agent discovery/call, registration service, no-history proof or runtime.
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
	hostRegistrationRecorded = "recorded"
	hostRegistrationRevoked  = "revoked"
)

type hostRegistrationIntent struct {
	Tenant             string `json:"tenant"`
	OperationID        string `json:"operation_id"`
	HostLabel          string `json:"host_label"`
	ChallengeReference string `json:"challenge_reference"`
}

func (i hostRegistrationIntent) valid() bool {
	return i.Tenant == PlatformTenantID && canonicalUUID(i.OperationID) && selectionText(i.HostLabel, 256) && strings.TrimSpace(i.HostLabel) == i.HostLabel && reservationKey.MatchString(i.ChallengeReference)
}

// Exact Agent dbcc871 host-store-observation-v1 payload, only local store
// label and schema. No epoch, daemon identity, deployment or lineage proof.
type localHostStoreObservation struct {
	HostID             string `json:"host_id"`
	StateSchemaVersion int    `json:"state_schema_version"`
	Scope              string `json:"scope"`
}

func (o localHostStoreObservation) valid() bool {
	return selectionText(o.HostID, 256) && strings.TrimSpace(o.HostID) == o.HostID && o.StateSchemaVersion == 1 && o.Scope == "local-store-only"
}

type hostRegistrationActor struct {
	ActorID       string    `json:"actor_id"`
	AccountTenant string    `json:"account_tenant"`
	AuthVersion   int64     `json:"auth_version"`
	Authority     string    `json:"authority"`
	Delegated     bool      `json:"delegated"`
	NotAfter      time.Time `json:"not_after"`
}

func (a hostRegistrationActor) valid(now time.Time) bool {
	return selectionText(a.ActorID, 128) && strings.TrimSpace(a.ActorID) == a.ActorID && a.AuthVersion >= 0 && a.Authority == "SYS_ADMIN" && !a.Delegated && !a.NotAfter.IsZero() && now.Before(a.NotAfter)
}

type verifiedHostRegistrationContext struct {
	Intent                hostRegistrationIntent    `json:"intent"`
	Actor                 hostRegistrationActor     `json:"actor"`
	ObservationCapability string                    `json:"observation_capability"`
	Observation           localHostStoreObservation `json:"observation"`
	// Stable canonical references from independent authentication/attestation.
	// No generated Docker ID or digest from label/empty Store. Production
	// verifier and registration protocol are not implemented here.
	DeploymentAnchorReference string `json:"deployment_anchor_reference"`
	StateLineageReference     string `json:"state_lineage_reference"`
	DaemonEpochReference      string `json:"daemon_epoch_reference"`
	DaemonScopeProofReference string `json:"daemon_scope_proof_reference"`
	ChallengeReceiptReference string `json:"challenge_receipt_reference"`
}

func (v verifiedHostRegistrationContext) valid(i hostRegistrationIntent, now time.Time) bool {
	return i.valid() && v.Intent == i && v.Actor.valid(now) && v.ObservationCapability == "host-store-observation-v1" && v.Observation.valid() && v.Observation.HostID == i.HostLabel &&
		reservationKey.MatchString(v.DeploymentAnchorReference) && reservationKey.MatchString(v.StateLineageReference) && reservationKey.MatchString(v.DaemonEpochReference) && reservationKey.MatchString(v.DaemonScopeProofReference) && reservationKey.MatchString(v.ChallengeReceiptReference)
}

type hostRevocationIntent struct {
	Tenant            string `json:"tenant"`
	RegistrationID    string `json:"registration_id"`
	RegistrationEpoch string `json:"registration_epoch"`
	OperationID       string `json:"operation_id"`
	ExpectedRevision  int64  `json:"expected_revision"`
}

func (i hostRevocationIntent) valid() bool {
	return i.Tenant == PlatformTenantID && canonicalUUID(i.RegistrationID) && canonicalUUID(i.RegistrationEpoch) && canonicalUUID(i.OperationID) && i.ExpectedRevision == 1
}

type verifiedHostRevocationContext struct {
	Intent hostRevocationIntent  `json:"intent"`
	Actor  hostRegistrationActor `json:"actor"`
}
type hostRegistrationAuthority interface {
	// Trusted independent enrollment verifier. Must authenticate challenge,
	// actual deployment anchor/daemon epoch/lineage and bind observed Store,
	// not accept arbitrary caller labels or refs. No production implementation.
	ResolveVerifiedHostRegistration(context.Context, *gorm.DB, hostRegistrationIntent) (verifiedHostRegistrationContext, error)
	ResolveVerifiedHostRevocation(context.Context, *gorm.DB, hostRevocationIntent) (verifiedHostRevocationContext, error)
}
type hostRegistrationRecord struct {
	RegistrationID string `json:"registration_id"`
	// CE-assigned evidence epoch reference, NOT an actual daemon epoch or
	// stable runtime identity or a never-provisioned claim.
	RegistrationEpoch string                          `json:"registration_epoch"`
	Context           verifiedHostRegistrationContext `json:"context"`
	RecordedUnixMilli int64                           `json:"recorded_unix_milli"`
}
type hostRevocationRecord struct {
	Context          verifiedHostRevocationContext `json:"context"`
	RevokedUnixMilli int64                         `json:"revoked_unix_milli"`
}
type hostRegistrationRow struct {
	RegistrationID        string `gorm:"column:registration_id;size:36;primaryKey"`
	RegistrationEpoch     string `gorm:"column:registration_epoch;size:36;not null;unique"`
	HostKey               string `gorm:"size:256;not null;unique"`
	DeploymentAnchor      string `gorm:"size:128;not null;unique"`
	StateLineage          string `gorm:"size:128;not null;unique"`
	DaemonEpoch           string `gorm:"size:128;not null;unique"`
	DaemonScopeProof      string `gorm:"size:128;not null;unique"`
	ChallengeReference    string `gorm:"size:128;not null;unique"`
	ChallengeReceipt      string `gorm:"size:128;not null;unique"`
	RegistrationOperation string `gorm:"size:36;not null;unique"`
	State                 string `gorm:"size:16;not null"`
	Revision              int64  `gorm:"not null"`
	RegistrationJSON      string `gorm:"column:registration_json;type:text;not null"`
	RegistrationSHA256    string `gorm:"column:registration_sha256;size:64;not null"`
	RevocationJSON        string `gorm:"column:revocation_json;type:text;not null;default:''"`
	RevocationSHA256      string `gorm:"column:revocation_sha256;size:64;not null;default:''"`
}

func (hostRegistrationRow) TableName() string { return "plugin_install_host_registration_evidence" }

type hostRegistrationEvidenceStore struct{ db func() *gorm.DB }

func verifiedHostActor(tx *gorm.DB, a hostRegistrationActor, now time.Time) error {
	if !a.valid(now) {
		return ErrSelectionConflict
	}
	var account struct{ ID string }
	res := tx.Table("users").Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").Where("id = ? AND status = 'N' AND auth_version = ? AND authority = 'SYS_ADMIN' AND COALESCE(tenant_id,'') = ?", a.ActorID, a.AuthVersion, a.AccountTenant).Take(&account)
	if res.Error != nil || account.ID != a.ActorID {
		return ErrSelectionConflict
	}
	return nil
}
func encodeHostEvidence(v any) (string, string, error) {
	b, err := json.Marshal(v)
	if err != nil || len(b) > 16384 {
		return "", "", ErrSelectionIntegrity
	}
	h := sha256.Sum256(b)
	return string(b), hex.EncodeToString(h[:]), nil
}
func encodeHostRegistration(r hostRegistrationRecord) (string, string, error) {
	if !canonicalUUID(r.RegistrationID) || !canonicalUUID(r.RegistrationEpoch) || r.RegistrationID == r.RegistrationEpoch || r.RecordedUnixMilli <= 0 || !r.Context.valid(r.Context.Intent, time.UnixMilli(r.RecordedUnixMilli)) {
		return "", "", ErrSelectionIntegrity
	}
	return encodeHostEvidence(r)
}
func encodeHostRevocation(r hostRevocationRecord) (string, string, error) {
	if r.RevokedUnixMilli <= 0 || !r.Context.Intent.valid() || !r.Context.Actor.valid(time.UnixMilli(r.RevokedUnixMilli)) {
		return "", "", ErrSelectionIntegrity
	}
	return encodeHostEvidence(r)
}

// Register only immutable host evidence. No silent replay/rebind, including
// retired labels or lineage/daemon anchor. A new UUID is a CE record label.
func (s *hostRegistrationEvidenceStore) stage(ctx context.Context, a hostRegistrationAuthority, i hostRegistrationIntent) (hostRegistrationRecord, error) {
	var out hostRegistrationRecord
	if s == nil || a == nil || !i.valid() {
		return out, ErrSelectionConflict
	}
	err := s.db().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		v, err := a.ResolveVerifiedHostRegistration(ctx, tx, i)
		if err != nil || !v.valid(i, time.Now().UTC()) || ctx.Err() != nil {
			return ErrSelectionConflict
		}
		if err = verifiedHostActor(tx, v.Actor, time.Now().UTC()); err != nil {
			return err
		}
		r := hostRegistrationRecord{uuid.NewString(), uuid.NewString(), v, time.Now().UTC().UnixMilli()}
		raw, hash, err := encodeHostRegistration(r)
		if err != nil {
			return err
		}
		row := hostRegistrationRow{RegistrationID: r.RegistrationID, RegistrationEpoch: r.RegistrationEpoch, HostKey: strings.ToLower(i.HostLabel), DeploymentAnchor: v.DeploymentAnchorReference, StateLineage: v.StateLineageReference, DaemonEpoch: v.DaemonEpochReference, DaemonScopeProof: v.DaemonScopeProofReference, ChallengeReference: i.ChallengeReference, ChallengeReceipt: v.ChallengeReceiptReference, RegistrationOperation: i.OperationID, State: hostRegistrationRecorded, Revision: 1, RegistrationJSON: raw, RegistrationSHA256: hash}
		// Actual database uniqueness arbitrates competing independent verified
		// requests. No overwrite or use-existing-winner behavior.
		if err = tx.Create(&row).Error; err != nil {
			return err
		}
		if err = verifiedHostActor(tx, v.Actor, time.Now().UTC()); err != nil || ctx.Err() != nil {
			return ErrSelectionConflict
		}
		out = r
		return nil
	})
	if err != nil {
		return hostRegistrationRecord{}, err
	}
	return out, nil
}
func readHostRegistration(tx *gorm.DB, id, epoch string, lock bool) (hostRegistrationRecord, hostRegistrationRow, error) {
	var r hostRegistrationRecord
	var row hostRegistrationRow
	if !canonicalUUID(id) || !canonicalUUID(epoch) {
		return r, row, ErrSelectionConflict
	}
	q := tx.Where("registration_id = ? AND registration_epoch = ?", id, epoch)
	if lock {
		q = q.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	if err := q.Take(&row).Error; err != nil {
		return r, row, err
	}
	if len(row.RegistrationJSON) > 16384 || json.Unmarshal([]byte(row.RegistrationJSON), &r) != nil {
		return hostRegistrationRecord{}, row, ErrSelectionIntegrity
	}
	raw, h, err := encodeHostRegistration(r)
	v := r.Context
	if err != nil || raw != row.RegistrationJSON || h != row.RegistrationSHA256 || r.RegistrationID != row.RegistrationID || r.RegistrationEpoch != row.RegistrationEpoch || row.HostKey != strings.ToLower(v.Intent.HostLabel) || row.DeploymentAnchor != v.DeploymentAnchorReference || row.StateLineage != v.StateLineageReference || row.DaemonEpoch != v.DaemonEpochReference || row.DaemonScopeProof != v.DaemonScopeProofReference || row.ChallengeReference != v.Intent.ChallengeReference || row.ChallengeReceipt != v.ChallengeReceiptReference || row.RegistrationOperation != v.Intent.OperationID {
		return hostRegistrationRecord{}, row, ErrSelectionIntegrity
	}
	switch row.State {
	case hostRegistrationRecorded:
		if row.Revision != 1 || row.RevocationJSON != "" || row.RevocationSHA256 != "" {
			return hostRegistrationRecord{}, row, ErrSelectionIntegrity
		}
	case hostRegistrationRevoked:
		var rev hostRevocationRecord
		if row.Revision != 2 || len(row.RevocationJSON) > 16384 || json.Unmarshal([]byte(row.RevocationJSON), &rev) != nil {
			return hostRegistrationRecord{}, row, ErrSelectionIntegrity
		}
		raw, h, err := encodeHostRevocation(rev)
		if err != nil || raw != row.RevocationJSON || h != row.RevocationSHA256 || rev.Context.Intent.RegistrationID != r.RegistrationID || rev.Context.Intent.RegistrationEpoch != r.RegistrationEpoch || rev.Context.Intent.OperationID == v.Intent.OperationID || rev.RevokedUnixMilli < r.RecordedUnixMilli {
			return hostRegistrationRecord{}, row, ErrSelectionIntegrity
		}
	default:
		return hostRegistrationRecord{}, row, ErrSelectionIntegrity
	}
	return r, row, nil
}

// Internal historical evidence read only. Separately authorized caller
// needed; a successful record does not assert current deployment or history.
func (s *hostRegistrationEvidenceStore) read(ctx context.Context, id, epoch string) (hostRegistrationRecord, string, int64, error) {
	var out hostRegistrationRecord
	var state string
	var rev int64
	err := s.db().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		r, row, err := readHostRegistration(tx, id, epoch, false)
		if err != nil {
			return err
		}
		out = r
		state = row.State
		rev = row.Revision
		return nil
	})
	if err != nil {
		return hostRegistrationRecord{}, "", 0, err
	}
	return out, state, rev, nil
}

// Administrative evidence revocation ONLY; no runtime effect or actual
// host disable. Revoked record and all unique anchors remain forever.
func (s *hostRegistrationEvidenceStore) revoke(ctx context.Context, a hostRegistrationAuthority, i hostRevocationIntent) error {
	if s == nil || a == nil || !i.valid() {
		return ErrSelectionConflict
	}
	return s.db().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		r, row, err := readHostRegistration(tx, i.RegistrationID, i.RegistrationEpoch, true)
		if err != nil {
			return err
		}
		if row.State != hostRegistrationRecorded || row.Revision != i.ExpectedRevision || i.OperationID == r.Context.Intent.OperationID {
			return ErrSelectionConflict
		}
		v, err := a.ResolveVerifiedHostRevocation(ctx, tx, i)
		if err != nil || v.Intent != i || ctx.Err() != nil {
			return ErrSelectionConflict
		}
		if err = verifiedHostActor(tx, v.Actor, time.Now().UTC()); err != nil {
			return err
		}
		rev := hostRevocationRecord{v, time.Now().UTC().UnixMilli()}
		if rev.RevokedUnixMilli < r.RecordedUnixMilli {
			return ErrSelectionConflict
		}
		raw, hash, err := encodeHostRevocation(rev)
		if err != nil {
			return err
		}
		res := tx.Model(&hostRegistrationRow{}).Where("registration_id = ? AND registration_epoch = ? AND state = ? AND revision = ? AND registration_sha256 = ? AND revocation_json = '' AND revocation_sha256 = ''", i.RegistrationID, i.RegistrationEpoch, hostRegistrationRecorded, i.ExpectedRevision, row.RegistrationSHA256).Updates(map[string]any{"state": hostRegistrationRevoked, "revision": 2, "revocation_json": raw, "revocation_sha256": hash})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrSelectionConflict
		}
		if err = verifiedHostActor(tx, v.Actor, time.Now().UTC()); err != nil || ctx.Err() != nil {
			return ErrSelectionConflict
		}
		return nil
	})
}
