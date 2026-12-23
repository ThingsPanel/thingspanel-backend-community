package notification

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"encore.app/l3-core/notification/contract"
)

func TestSelfServiceTenantBoundary(t *testing.T) {
	svc := &ManagementService{}
	for _, tc := range []struct {
		role, tenant string
		allowed      bool
	}{
		{"TENANT_ADMIN", "a", true}, {"TENANT_USER", "a", false}, {"SYS_ADMIN", "a", false}, {"TENANT_ADMIN", "", false}, {"SYS_ADMIN", "", false},
	} {
		ctx := withVerifiedUserPrincipal(context.Background(), UserPrincipal{UserID: "u", TenantID: tc.tenant, Roles: []string{tc.role}})
		got, err := svc.accountTenant(ctx, nil, "")
		if (err == nil) != tc.allowed || tc.allowed && got != "a" {
			t.Fatalf("unexpected scope for %s tenant %q", tc.role, tc.tenant)
		}
	}
}

func TestVerificationMailboxContract(t *testing.T) {
	raw := []byte(`{"host":"smtp.example.org","from_email":"sender@example.org","from_password":"fixture","port":465,"ssl":true,"version":2}`)
	var cfg mailboxUpdate
	if err := contract.DecodeStrictJSON(raw, &cfg); err != nil || cfg.Password != "fixture" || cfg.Version != 2 || !cfg.SSL {
		t.Fatalf("valid configuration rejected: %v", err)
	}
	public, err := json.Marshal(cfg.VerificationMailbox)
	if err != nil || strings.Contains(string(public), "password") || strings.Contains(string(public), "fixture") {
		t.Fatal("public configuration exposed credential")
	}
	if contract.DecodeStrictJSON([]byte(`{"tenantId":"tenant-a","version":2}`), &cfg) == nil {
		t.Fatal("tenant override accepted")
	}
}

func TestVerificationMailboxOverride(t *testing.T) {
	store, _ := newMigratedTestStore(t)
	ctx := context.Background()
	fallback := json.RawMessage(`{"from_password":"existing"}`)
	if cfg, v, err := store.verificationMailbox(ctx, fallback); err != nil || v != 0 || string(cfg) != string(fallback) {
		t.Fatal("deployment configuration not preserved")
	}
	updated := []byte(`{"from_password":"new"}`)
	if err := store.saveMailbox(ctx, 0, updated, "actor"); err != nil {
		t.Fatal(err)
	}
	if err := store.saveMailbox(ctx, 0, fallback, "actor"); !errors.Is(err, ErrManagementConflict) {
		t.Fatal("stale configuration accepted")
	}
	if cfg, v, err := store.verificationMailbox(ctx, fallback); err != nil || v != 1 || string(cfg) != string(updated) {
		t.Fatalf("saved configuration unavailable: %v", err)
	}
}
