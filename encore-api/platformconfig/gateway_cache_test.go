package platformconfig

import (
	"context"
	"encoding/json"
	"encore.app/platformconfig/store"
	"encore.dev/beta/errs"
	"os"
	"path/filepath"
	"testing"
)

func TestGatewayCacheLegacyRequiresExplicitConfiguration(t *testing.T) {
	t.Setenv("TP_AUTH_MODE", "legacy-jwt")
	s := Service{login: &store.LoginStore{}}
	if err := s.ProjectGatewayMemberships(context.Background(), &GatewayProjection{Tenant: "isolated"}); errs.Code(err) != errs.Unavailable {
		t.Fatalf("missing cache did not fail closed: %v", err)
	}
	for _, url := range []string{"", "redis://127.0.0.1:6379/1"} {
		cfg := map[string]string{"databaseURL": "postgres://localhost/ThingsPanel", "expectedDatabase": "ThingsPanel", "schema": "public", "messagesFile": "/messages.yaml"}
		if url != "" {
			cfg["gatewayRedisURL"] = url
		}
		f := filepath.Join(t.TempDir(), "owner.json")
		body, _ := json.Marshal(cfg)
		if err := os.WriteFile(f, body, 0600); err != nil {
			t.Fatal(err)
		}
		parsed, err := readConfig(f)
		if err != nil || parsed.GatewayRedisURL != url {
			t.Fatalf("owner configuration compatibility: %v", err)
		}
	}
}
