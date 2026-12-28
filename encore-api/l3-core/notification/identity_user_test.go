package notification

import (
	"crypto/sha256"
	"encoding/json"
	"encore.app/l3-core/notification/contract"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPlatformAdminMayAuthenticateWithoutTenantButCannotUseTenantResources(t *testing.T) {
	principal := UserPrincipal{UserID: "platform-user-1", Roles: []string{"SYS_ADMIN"}, Scopes: scopesForAuthority("SYS_ADMIN")}
	if err := requireUserCapability(principal, "plugin_manage"); err != nil {
		t.Fatalf("platform plugin management should be allowed: %v", err)
	}
	if err := requireUserCapability(principal, "platform_read"); err != nil {
		t.Fatalf("global plugin read should be allowed: %v", err)
	}
	if err := requireUserCapability(principal, "manage"); err != ErrTenantContextRequired {
		t.Fatalf("tenant management without a selected tenant error=%v", err)
	}
	if err := requireNotificationScope(principal, "notification:read"); err == nil {
		t.Fatal("tenant group/read scope was accepted without tenant context")
	} else if core, ok := err.(*CoreFailure); !ok || core.Status != http.StatusForbidden || core.Reason != "tenant_context_required" {
		t.Fatalf("tenant scope failure=%v", err)
	}
	if got := platformActorScope(principal); got != "platform-user:platform-user-1" {
		t.Fatalf("platform idempotency namespace=%q", got)
	}

}
func TestTenantlessPlatformAdminGetsExplicitTenantContextForbiddenFromTenantAPI(t *testing.T) {
	infraPath := filepath.Join(t.TempDir(), "infra.json")
	infra := []byte(`{}`)
	if err := os.WriteFile(infraPath, infra, 0600); err != nil {
		t.Fatal("write guard fixture")
	}
	infraHash := sha256.Sum256(infra)
	env := []byte("ENCORE_INFRA_CONFIG_PATH=" + infraPath + "\x00NOTIFICATION_ENCORE_INFRA_CONFIG_PATH=" + infraPath + "\x00")
	privacy := &PrivacyGuard{infraPath: infraPath, infraHash: infraHash, verified: true, readEnv: func() ([]byte, error) { return env, nil }, linux: true}
	service := &ManagementService{sessions: validationSessionFixture{}, privacy: privacy, clock: time.Now}
	token := makePluginGrantToken("fixture", "platform-user-1", "", "SYS_ADMIN")
	request := httptest.NewRequest("GET", "/api/v2/notification-instances", nil)
	request.Header.Set("Authorization", "Bearer "+token)
	response := httptest.NewRecorder()
	NewManagementHTTPHandler(service).ServeHTTP(response, request)
	var body contract.DomainError
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode HTTP error: %v", err)
	}
	if response.Code != http.StatusForbidden || body.Details.Reason != "tenant_context_required" {
		t.Fatalf("tenantless platform tenant API response=%d reason=%q", response.Code, body.Details.Reason)
	}
}
