package notification

import (
	"os"
	"path/filepath"
	"testing"
)

func crossProcessPrivacyFixture(t *testing.T) *PrivacyGuard {
	t.Helper()
	path := filepath.Join(t.TempDir(), "infra.json")
	if err := os.WriteFile(path, []byte(`{"log_config":"info"}`), 0600); err != nil {
		t.Fatal("write isolated privacy fixture")
	}
	env := []byte("ENCORE_INFRA_CONFIG_PATH=" + path + "\x00NOTIFICATION_ENCORE_INFRA_CONFIG_PATH=" + path + "\x00")
	guard, err := newPrivacyGuard(func() ([]byte, error) { return env, nil }, "linux")
	if err != nil {
		t.Fatal("construct isolated privacy guard")
	}
	return guard
}
