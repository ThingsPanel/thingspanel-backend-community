package notification

import (
	"context"
	"encoding/json"
	"encore.app/l3-core/notification/contract"
	"strings"
	"testing"
	"time"
)

func TestGenericSelectionBoundaries(t *testing.T) {
	for _, s := range []installSelection{{"example.robot", "1.0.0"}, {"vendor.sms", "0.12.4"}} {
		if !genericSelection(s) || !validInstallSelection(s) {
			t.Fatalf("rejected %+v", s)
		}
	}
	for _, s := range []installSelection{{"example", "1.0.0"}, {"Example.robot", "1.0.0"}, {"example.robot", "01.0.0"}, {"example.robot", "1.0.0-beta"}, {"thingspanel.aliyunsms", "2.0.0"}} {
		if genericSelection(s) {
			t.Fatalf("accepted %+v", s)
		}
	}
	t.Setenv("NOTIFICATION_INSTALL_SOCKET", "/tmp/test/install.sock")
	if installerSocket(installSelection{"example.robot", "1.0.0"}) != "/tmp/test/generic.sock" {
		t.Fatal("generic socket not isolated")
	}
	t.Setenv("TP_INSTALL_TEST_LOOPBACK", "")
	if validGenericOrigin("http://127.0.0.1:45930") {
		t.Fatal("loopback must be gated")
	}
	t.Setenv("TP_INSTALL_TEST_LOOPBACK", "1")
	if !validGenericOrigin("http://127.0.0.1:45930") {
		t.Fatal("test loopback unavailable")
	}
}

func TestGenericUpgradePreservesRegistration(t *testing.T) {
	store, db := newMigratedTestStore(t)
	_ = db
	ctx := context.Background()
	m := contract.PluginManifestV1{APIVersion: "1.0", PluginID: "example.robot", PluginVersion: "1.0.0", Name: "Robot", Channels: []contract.Channel{contract.ChannelIM}, ContentModes: []string{"text"}, ConfigSchema: json.RawMessage(`{"type":"object"}`), RecipientSchema: json.RawMessage(`{"type":"object"}`), SecretFields: []string{"token"}}
	request := contract.PluginRegistration{PluginID: m.PluginID, PluginVersion: m.PluginVersion, Origin: genericPluginOrigin, AuthSecret: "unique-plugin-token", ManifestDigest: strings.Repeat("a", 64)}
	p, err := store.RegisterPlatformPlugin(ctx, "platform:generic-test", "generic-register-001", strings.Repeat("b", 64), request, m)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"1.1.0", "1.0.0"} {
		request.PluginVersion = v
		m.PluginVersion = v
		if err = store.upgradeAliyun(ctx, p.ID, request, m); err != nil {
			t.Fatal(err)
		}
		var id, version string
		if err = db.QueryRowContext(ctx, `SELECT id,plugin_version FROM notification_plugin_registrations WHERE id=$1`, p.ID).Scan(&id, &version); err != nil || id != p.ID || version != v {
			t.Fatalf("identity/version changed: %s %s %v", id, version, err)
		}
	}
	m.ConfigSchema = json.RawMessage(`{"type":"object","required":["new"]}`)
	if store.upgradeAliyun(ctx, p.ID, request, m) == nil {
		t.Fatal("incompatible schema accepted")
	}
}

func TestGenericInstallDatabaseLockBlocksClaims(t *testing.T) {
	store, db := newMigratedTestStore(t)
	unlock, err := store.lockGenericRelease(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		unlock()
		t.Fatal(err)
	}
	_, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock_shared(742190643)`)
	_ = tx.Rollback()
	unlock()
	if err == nil {
		t.Fatal("installation did not exclude parallel claims")
	}
	tx, err = db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(context.Background(), `SELECT pg_advisory_xact_lock_shared(742190643)`); err != nil {
		t.Fatal(err)
	}
}
