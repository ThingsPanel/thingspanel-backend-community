package notification

import (
	"context"
	"database/sql"
	"encoding/json"
	"encore.app/l3-core/notification/contract"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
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
	if installerSocket(installSelection{"example.robot", "1.0.0"}) != filepath.FromSlash("/tmp/test/generic.sock") {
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
	m := contract.PluginManifestV1{APIVersion: "1.0", PluginID: "example.robot", PluginVersion: "1.0.0", Name: "Robot", Channels: []contract.Channel{contract.ChannelIM}, ContentModes: []string{"text"}, ConfigSchema: json.RawMessage(`{"type":"object","properties":{"token":{"type":"string"},"limit":{"type":"integer","maximum":9007199254740993}}}`), RecipientSchema: json.RawMessage(`{"type":"object"}`), SecretFields: []string{"token"}}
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
	unlock, err := store.lockGenericRelease(context.Background(), "example.robot")
	if err != nil {
		t.Fatal(err)
	}
	// Inspect the actual lock state. Pool startup and a slow connection must
	// never be mistaken for a conflicting claim.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	probe := func(plugin string) (bool, error) {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return false, err
		}
		defer tx.Rollback()
		var acquired bool
		err = tx.QueryRowContext(ctx, `SELECT pg_try_advisory_xact_lock_shared(hashtextextended($1,742190643))`, plugin).Scan(&acquired)
		return acquired, err
	}
	other, otherErr := probe("thingspanel.smtp")
	same, sameErr := probe("example.robot")
	unlock()
	if otherErr != nil || sameErr != nil || !other || same {
		t.Fatalf("unexpected plugin lock state: unrelated=%t (%v), installing=%t (%v)", other, otherErr, same, sameErr)
	}
	if acquired, err := probe("example.robot"); err != nil || !acquired {
		t.Fatalf("claim still blocked after unlock: %v", err)
	}
}

func TestGenericCatalogCacheAndFreshInstall(t *testing.T) {
	dir, dirErr := os.MkdirTemp("", "ng-")
	if dirErr != nil {
		t.Fatal(dirErr)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	t.Setenv("NOTIFICATION_INSTALL_SOCKET", filepath.Join(dir, "install.sock"))
	listener, err := net.Listen("unix", filepath.Join(dir, "generic.sock"))
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = fmt.Fprintf(w, `{"items":[{"pluginId":"example.robot","pluginVersion":"1.0.0","manifestSha256":"%s"}]}`, strings.Repeat("a", 64))
	})}
	go server.Serve(listener)
	defer server.Close()
	for i := 0; i < 3; i++ {
		if _, _, err = fetchGenericCatalog(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("runtime catalog requests = %d", calls.Load())
	}
	if _, err = selectedGenericEntry(context.Background(), installSelection{"example.robot", "1.0.0"}); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatal("installation reused runtime metadata cache")
	}
}

func TestGenericDirectTargetRestrictions(t *testing.T) {
	t.Setenv("NOTIFICATION_INSTALL_SOCKET", "/isolated/direct-target/install.sock")
	metadata := genericCatalogEntry{PluginID: "example.robot", PluginVersion: "1.0.0"}
	metadata.UI.Recipient.Fixed = &struct {
		Kind    string `json:"kind"`
		Address string `json:"address"`
	}{"chat_id", "default"}
	metadata.UI.Templates.ConfigField = "templates"
	genericCatalogCache.Lock()
	genericCatalogCache.socket = genericSocket()
	genericCatalogCache.expires = time.Now().Add(time.Minute)
	genericCatalogCache.entries = []genericCatalogEntry{metadata}
	genericCatalogCache.err = nil
	genericCatalogCache.Unlock()
	plugin := contract.PluginView{Manifest: contract.PluginManifestSummary{PluginID: metadata.PluginID, PluginVersion: metadata.PluginVersion}}
	instance := contract.InstanceView{Config: map[string]json.RawMessage{"templates": json.RawMessage(`["approved"]`)}}
	delivery := contract.SubmitDelivery{Recipient: contract.Recipient{Kind: "chat_id", Address: "attacker"}, Content: contract.Content{Kind: "template", Template: &contract.TemplateContent{ID: "approved"}}}
	if validateGenericDeliveryMetadata(context.Background(), plugin, instance, delivery) == nil {
		t.Fatal("direct submission overwrote fixed target")
	}
	delivery.Recipient.Address = "default"
	delivery.Content.Template.ID = "other"
	if validateGenericDeliveryMetadata(context.Background(), plugin, instance, delivery) == nil {
		t.Fatal("direct submission bypassed template allowlist")
	}
	delivery.Content.Template.ID = "approved"
	if err := validateGenericDeliveryMetadata(context.Background(), plugin, instance, delivery); err != nil {
		t.Fatal(err)
	}
}

func TestLegacyReceiptPollingDoesNotFetchGenericCatalog(t *testing.T) {
	store, _ := newMigratedTestStore(t)
	dir, dirErr := os.MkdirTemp("", "ng-")
	if dirErr != nil {
		t.Fatal(dirErr)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	t.Setenv("NOTIFICATION_INSTALL_SOCKET", filepath.Join(dir, "install.sock"))
	listener, err := net.Listen("unix", filepath.Join(dir, "generic.sock"))
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); http.Error(w, "unavailable", 503) })}
	go server.Serve(listener)
	defer server.Close()
	if _, _, _, err = store.claimSMSQuery(context.Background()); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("empty polling: %v", err)
	}
	if calls.Load() != 0 {
		t.Fatalf("legacy polling fetched generic catalog %d times", calls.Load())
	}
}

func TestGenericManifestJSONComparisonPreservesNumbers(t *testing.T) {
	if !equalManifestJSON([]byte(`{"type":"object","properties":{"a":{"type":"string"},"b":{"maximum":9007199254740993}}}`), []byte(`{"properties":{"b":{"maximum":9007199254740993},"a":{"type":"string"}},"type":"object"}`)) {
		t.Fatal("object order changed compatibility")
	}
	if equalManifestJSON([]byte(`{"maximum":9007199254740993}`), []byte(`{"maximum":9007199254740992}`)) {
		t.Fatal("large integer precision lost")
	}
}
