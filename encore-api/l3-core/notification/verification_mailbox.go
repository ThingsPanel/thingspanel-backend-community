package notification

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"

	"encore.app/l3-core/notification/contract"
)

type VerificationMailbox struct {
	Host  string `json:"host"`
	Port  int    `json:"port"`
	Email string `json:"from_email"`
	SSL   bool   `json:"ssl"`
}
type VerificationSMTPConfig struct {
	VerificationMailbox
	Password string `json:"from_password"`
}
type mailboxUpdate struct {
	VerificationSMTPConfig
	Version int64 `json:"version"`
}

func mailboxAAD(v int64) SnapshotAAD {
	return SnapshotAAD{ScopeKind: "platform", ResourceID: "platform-verification-smtp", Version: v, Purpose: "verification-mailbox", Slot: "smtp"}
}

func (s *Store) verificationMailbox(ctx context.Context, fallback json.RawMessage) (json.RawMessage, int64, error) {
	db, err := s.database()
	if err != nil {
		return nil, 0, err
	}
	var v int64
	var sealed ProtectedSnapshot
	err = db.QueryRowContext(ctx, "SELECT version,key_ref,ciphertext,aad_version FROM notification_verification_mailbox WHERE singleton").Scan(&v, &sealed.KeyRef, &sealed.Ciphertext, &sealed.AADVersion)
	if errors.Is(err, sql.ErrNoRows) {
		return fallback, 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	data, err := s.open(ctx, mailboxAAD(v), sealed)
	return data, v, err
}

func (s *Store) saveMailbox(ctx context.Context, version int64, raw []byte, actor string) error {
	db, err := s.database()
	if err != nil {
		return err
	}
	sealed, err := s.seal(ctx, mailboxAAD(version+1), raw)
	if err != nil {
		return err
	}
	res, err := db.ExecContext(ctx, `INSERT INTO notification_verification_mailbox(version,key_ref,ciphertext,aad_version,updated_by)
 VALUES($1::bigint+1,$2,$3,$4,$5) ON CONFLICT(singleton) DO UPDATE SET version=excluded.version,key_ref=excluded.key_ref,ciphertext=excluded.ciphertext,aad_version=excluded.aad_version,updated_by=excluded.updated_by,updated_at=NOW()
 WHERE notification_verification_mailbox.version=$1`, version, sealed.KeyRef, sealed.Ciphertext, sealed.AADVersion, actor)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected != 1 {
		return ErrManagementConflict
	}
	return nil
}

func (h *ManagementHTTPHandler) verificationSettings(w http.ResponseWriter, r *http.Request, p UserPrincipal) {
	store, ok := h.service.instances.(*Store)
	if !ok || h.service.pluginHTTP == nil || h.service.privacy == nil || h.service.privacy.Check() != nil {
		writeManagementError(w, r, 503, ErrManagementUnavailable)
		return
	}
	ctx := r.Context()
	raw, v, err := store.verificationMailbox(ctx, json.RawMessage(strings.TrimSpace(os.Getenv("NOTIFICATION_VERIFICATION_SMTP_CONFIG"))))
	var cfg VerificationSMTPConfig
	if err != nil || (len(raw) > 0 && json.Unmarshal(raw, &cfg) != nil) {
		writeManagementError(w, r, 503, ErrManagementUnavailable)
		return
	}
	switch r.Method {
	case http.MethodGet:
	case http.MethodPut:
		var update mailboxUpdate
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 16384))
		if err != nil || contract.DecodeStrictJSON(body, &update) != nil {
			writeManagementError(w, r, 400, ErrManagementInvalid)
			return
		}
		if update.Version != v {
			writeManagementError(w, r, 409, ErrManagementConflict)
			return
		}
		if update.Password == "" && cfg.VerificationMailbox == update.VerificationMailbox {
			update.Password = cfg.Password
		}
		if update.Password == "" {
			writeManagementError(w, r, 400, ErrManagementInvalid)
			return
		}
		cfg = update.VerificationSMTPConfig
		raw, err = json.Marshal(cfg)
		if err != nil || len(raw) > 16384 {
			writeManagementError(w, r, 400, ErrManagementInvalid)
			return
		}
		runtime, err := store.verificationRuntime(ctx, os.Getenv("NOTIFICATION_DEFAULT_SMTP_PLUGIN_ORIGIN"))
		if err != nil {
			writeManagementError(w, r, 503, ErrManagementUnavailable)
			return
		}
		validation, err := h.service.pluginHTTP.ValidateInstance(ctx, runtime, contract.PluginValidateRequestV1{APIVersion: "1.0", TenantID: "platform", InstanceID: "platform-verification-smtp", ConfigVersion: v + 1, Config: raw})
		if err != nil {
			writeManagementError(w, r, 503, ErrManagementUnavailable)
			return
		}
		if !validation.Valid {
			writeManagementError(w, r, 400, ErrManagementInvalid)
			return
		}
		if err = store.saveMailbox(ctx, v, raw, p.UserID); err != nil {
			if errors.Is(err, ErrManagementConflict) {
				writeManagementError(w, r, 409, err)
			} else {
				writeManagementError(w, r, 503, ErrManagementUnavailable)
			}
			return
		}
		v++
	default:
		writeManagementError(w, r, 405, ErrManagementInvalid)
		return
	}
	writeManagementSuccess(w, r, 200, struct {
		VerificationMailbox
		Version    int64 `json:"version"`
		Configured bool  `json:"configured"`
	}{cfg.VerificationMailbox, v, cfg.Password != ""})
}
