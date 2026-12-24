package authcore

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"

	"golang.org/x/crypto/bcrypt"
)

type passwordChange struct {
	Old      string `json:"old_password"`
	Password string `json:"password"`
	Salt     string `json:"salt"`
}

// The personal-center client encrypts only the new password. Wrong old
// passwords are business errors; a 401 would log out a valid session.
func (h *HTTP) ChangePassword(w http.ResponseWriter, r *http.Request) {
	s := h.Runtime.Core
	u, err := s.CheckSelf(r)
	if err != nil {
		reply(w, nil, err)
		return
	}
	store, ok := s.Accounts.(interface {
		allowSelf(context.Context, User, string) error
		replacePassword(context.Context, User, string) error
	})
	if !ok {
		reply(w, nil, ErrUnavailable)
		return
	}
	ctx := r.Context()
	if err = store.allowSelf(ctx, u, "api/v1/board/user/update/password"); err != nil {
		reply(w, nil, err)
		return
	}
	reject := func(code int, zh, en string) {
		message := zh
		if strings.HasPrefix(strings.ToLower(r.Header.Get("Accept-Language")), "en") {
			message = en
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(map[string]any{"code": code, "message": message, "data": nil})
	}
	if strings.EqualFold(u.Email, "test@test.cn") {
		reject(200044, "不允许修改密码", "Password modification not allowed")
		return
	}
	var in passwordChange
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	dec.DisallowUnknownFields()
	if err != nil || media != "application/json" || dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF || in.Old == "" || len(in.Old) > 72 || in.Password == "" || len(in.Password) > 4096 || len(in.Salt) > 128 {
		http.Error(w, "invalid password change request", http.StatusBadRequest)
		return
	}

	if err = s.Limit(ctx, "password-change:"+u.ID, 5); err != nil {
		reply(w, nil, err)
		return
	}
	if bcrypt.CompareHashAndPassword([]byte(u.Password), []byte(in.Old)) != nil {
		reject(200045, "旧密码验证失败", "Old password verification failed")
		return
	}
	password, err := s.decodePassword(ctx, in.Password, in.Salt)
	if errors.Is(err, ErrUnauthorized) {
		reject(200043, "密码解密失败", "Password decryption failed")
		return
	}
	if err != nil {
		reply(w, nil, err)
		return
	}
	if len(password) < 6 {
		reject(200040, "密码长度不足", "Password is too short")
		return
	}
	if !validPassword(password) {
		reject(200054, "密码不符合要求", "Password does not meet requirements")
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		reply(w, nil, ErrUnavailable)
		return
	}
	reply(w, nil, store.replacePassword(ctx, u, string(hash)))
}

// Compare the authenticated snapshot and revoke all issued sessions, including
// delegated and push sessions, in the same atomic update as the password.
func (a *SQLAccounts) replacePassword(ctx context.Context, u User, hash string) error {
	result, err := a.dx().ExecContext(ctx, `UPDATE users SET password=$1,updated_at=now(),password_last_updated=now(),auth_version=auth_version+1
 WHERE id=$2 AND COALESCE(tenant_id,'')=$3 AND auth_version=$4 AND password=$5 AND status='N' AND authority=$6 AND email=$7`, hash, u.ID, u.TenantID, u.Version, u.Password, u.Authority, u.Email)
	if err != nil {
		return ErrUnavailable
	}
	n, err := result.RowsAffected()
	if err != nil {
		return ErrUnavailable
	}
	if n != 1 {
		return ErrConflict
	}
	return nil
}
