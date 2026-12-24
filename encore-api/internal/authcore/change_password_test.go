package authcore

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

type passwordAccounts struct{ *memoryAccounts }

func (a passwordAccounts) allowSelf(_ context.Context, _ User, path string) error {
	if path != "api/v1/board/user/update/password" {
		return ErrForbidden
	}
	return nil
}
func (a passwordAccounts) replacePassword(_ context.Context, u User, hash string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.user.ID != u.ID || a.user.Version != u.Version || a.user.TenantID != u.TenantID || a.user.Password != u.Password {
		return ErrConflict
	}
	a.user.Password = hash
	a.user.Version++
	return nil
}

func TestChangeOwnPassword(t *testing.T) {
	s, a, _ := fixture(t)
	a.share = true
	s.Accounts = passwordAccounts{a}
	h := HTTP{Runtime: &Runtime{Core: s}}
	ctx := context.Background()
	original := a.user
	issue := func(u User) string {
		session, err := s.Issue(ctx, u)
		if err != nil {
			t.Fatal(err)
		}
		return session.Token
	}
	token, second := issue(original), issue(original)
	const valid = `{"old_password":"correct-password","password":"changed123","salt":""}`
	check := func(body string, key bool, want int) {
		t.Helper()
		req := httptest.NewRequest("POST", "/api/v1/board/user/update/password", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Token", token)
		if key {
			req.Header.Set("X-Api-Key", "key")
		}
		w := httptest.NewRecorder()
		h.ChangePassword(w, req)
		code := w.Code
		if code == 200 {
			var envelope struct{ Code int }
			if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil {
				t.Fatal(err)
			}
			code = envelope.Code
		}
		if code != want {
			t.Fatalf("got %d, want %d", code, want)
		}
	}
	check(valid, true, 401)
	a.user.Email = "test@test.cn"
	check(valid, false, 200044)
	a.user = original
	delegated := original
	delegated.ActorID = original.ID
	delegated.Delegated = true
	own := token
	token = issue(delegated)
	check(valid, false, 403)
	token = own
	check(valid+"{}", false, 400)
	check(strings.Replace(valid, "{", `{"tenant_id":"other",`, 1), false, 400)
	check(strings.Replace(valid, "correct-password", "wrong", 1), false, 200045)
	check(strings.Replace(valid, "changed123", "weak", 1), false, 200040)
	a.user.TenantID = "other"
	check(valid, false, 401)
	a.user = original
	if _, err := s.Check(ctx, second); err != nil {
		t.Fatal(err)
	}
	check(valid, false, 200)
	if a.user.Version != original.Version+1 || bcrypt.CompareHashAndPassword([]byte(a.user.Password), []byte("changed123")) != nil {
		t.Fatal("new password or version missing")
	}
	for _, raw := range []string{token, second} {
		if _, err := s.Check(ctx, raw); !errors.Is(err, ErrUnauthorized) {
			t.Fatal("old session remained valid")
		}
	}
	if _, err := s.VerifyPassword(ctx, original.Email, "correct-password", ""); !errors.Is(err, ErrUnauthorized) {
		t.Fatal("old password remained valid")
	}
	if _, err := s.VerifyPassword(ctx, original.Email, "changed123", ""); err != nil {
		t.Fatal(err)
	}
}
