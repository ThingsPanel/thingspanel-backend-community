package notification

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"encore.app/l3-core/notification/contract"
	"errors"
	"strings"
	"testing"
	"time"
)

type RoomFixture struct {
	GroupID  string
	Instance string
	Store    *Store
}

func (s RoomFixture) ResolvePublished(context.Context, string, string, int64) (contract.GroupView, error) {
	return contract.GroupView{ID: s.GroupID, Revision: 1, Enabled: true, Bindings: []contract.GroupBinding{{BindingID: "room", InstanceID: s.Instance, RecipientSource: json.RawMessage(`{"kind":"literal","recipient":{"kind":"email","address":"room@local.invalid"}}`), ContentBinding: json.RawMessage(`{"kind":"text","title":"{{subject}}","text":"{{text}}"}`)}}}, nil
}
func (s RoomFixture) Core() *Core {
	return &Core{Store: s.Store, Planner: &SourceResolver{Groups: s.Store, Policies: s.Store, ValidateTarget: func(context.Context, string, contract.SubmitDelivery) error { return nil }}}
}

type roomtestSnapshotProtector struct {
	key []byte
}

func roomcreateFixtureInstance(t *testing.T, store *Store, tenantID string) string {
	t.Helper()
	ctx := context.Background()
	manifest := contract.PluginManifestV1{
		APIVersion: "1.0", PluginID: "fixture-plugin", Name: "Fixture plugin", PluginVersion: "1.0.0",
		Channels: []contract.Channel{contract.ChannelEmail}, ContentModes: []string{"text"},
		ConfigSchema: json.RawMessage(`{"type":"object"}`), RecipientSchema: json.RawMessage(`{"type":"object"}`),
		SecretFields: []string{"token"},
	}
	plugin, err := store.RegisterPlugin(ctx, tenantID, "fixture-plugin-reg-001", strings.Repeat("a", 64), contract.PluginRegistration{
		PluginID: manifest.PluginID, PluginVersion: manifest.PluginVersion, Origin: "https://fixture.example.test", AuthSecret: "fixture-auth-value", ManifestDigest: strings.Repeat("b", 64),
	}, manifest)
	if err != nil {
		t.Fatalf("create fixture plugin: %v", err)
	}
	roomgrantFixturePlugin(t, store, tenantID, plugin.ID)
	instance, err := store.CreateInstance(ctx, tenantID, "fixture-instance-001", strings.Repeat("c", 64), contract.InstanceCreate{
		PluginRegistrationID: plugin.ID, Name: "fixture account", Channel: contract.ChannelEmail,
		Config: json.RawMessage(`{"region":"test"}`), ProviderIdentity: map[string]string{"account": "fixture"},
	}, map[string]string{"token": "fixture-instance-secret"})
	if err != nil {
		t.Fatalf("create fixture instance: %v", err)
	}
	enabled := true
	if _, err := store.UpdateInstance(ctx, tenantID, instance.ID, "fixture-instance-enable-01", strings.Repeat("d", 64), contract.InstanceUpdate{ExpectedVersion: 1, Enabled: &enabled}); err != nil {
		t.Fatalf("enable fixture instance: %v", err)
	}
	return instance.ID
}

func roomgrantFixturePlugin(t *testing.T, store *Store, tenantID, registrationID string) {
	t.Helper()
	key := "fixture-grant-" + registrationID
	digest := strings.Repeat("f", 64)
	_, _, err := store.SetPluginGrant(context.Background(), tenantID, registrationID, key, digest, contract.PluginGrantUpdate{
		PluginRegistrationID: registrationID, TenantID: tenantID, Enabled: true, ExpectedVersion: 0,
	})
	if err != nil {
		t.Fatalf("create explicit fixture plugin grant: %v", err)
	}
}

func roomfixtureSubmission(instanceID string, recipient string) contract.NotificationSubmit {
	expires := time.Now().UTC().Add(10 * time.Minute).Format(time.RFC3339)
	text := "fixture notification body"
	return contract.NotificationSubmit{
		Source: contract.SourceRef{Type: "test", ID: "fixture-source"}, ExpiresAt: expires,
		Deliveries: []contract.SubmitDelivery{{InstanceID: instanceID, Recipient: contract.Recipient{Kind: "email", Address: recipient}, Content: contract.Content{Kind: "text", Text: &text}}},
	}
}

func roomnewTestSnapshotProtector() *roomtestSnapshotProtector {
	sum := sha256.Sum256([]byte("notification fixture key, not a real credential"))
	return &roomtestSnapshotProtector{key: sum[:]}
}

func (p *roomtestSnapshotProtector) Seal(_ context.Context, aad SnapshotAAD, plaintext []byte) (ProtectedSnapshot, error) {
	block, err := aes.NewCipher(p.key)
	if err != nil {
		return ProtectedSnapshot{}, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return ProtectedSnapshot{}, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return ProtectedSnapshot{}, err
	}
	aadBytes, err := json.Marshal(aad)
	if err != nil {
		return ProtectedSnapshot{}, err
	}
	ciphertext := append(nonce, gcm.Seal(nil, nonce, plaintext, aadBytes)...)
	return ProtectedSnapshot{KeyRef: "test-key-v1", Ciphertext: ciphertext, AADVersion: 1}, nil
}

func (p *roomtestSnapshotProtector) Open(_ context.Context, aad SnapshotAAD, protected ProtectedSnapshot) ([]byte, error) {
	block, err := aes.NewCipher(p.key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(protected.Ciphertext) < gcm.NonceSize() {
		return nil, errors.New("invalid fixture ciphertext")
	}
	aadBytes, err := json.Marshal(aad)
	if err != nil {
		return nil, err
	}
	nonce := protected.Ciphertext[:gcm.NonceSize()]
	return gcm.Open(nil, nonce, protected.Ciphertext[gcm.NonceSize():], aadBytes)
}

func WorkerFixtureDB(t *testing.T, db *sql.DB, tenant string) RoomFixture {
	store, err := NewStore(StoreOptions{DB: db, Protector: roomnewTestSnapshotProtector(), RetryPolicy: JitteredRetryPolicy{BaseDelay: time.Second, MaxDelay: time.Second, Jitter: func(time.Duration) time.Duration { return 0 }}})
	if err != nil {
		t.Fatal(err)
	}
	f := RoomFixture{Instance: roomcreateFixtureInstance(t, store, tenant), Store: store}
	g, _ := f.ResolvePublished(context.Background(), tenant, "", 1)
	view, err := store.CreateGroup(context.Background(), tenant, "group-create-room", strings.Repeat("1", 64), contract.GroupCreate{Name: "Room", Enabled: true, Bindings: g.Bindings})
	if err != nil {
		t.Fatal(err)
	}
	f.GroupID = view.ID
	store.managedSourceDeployment = "room"
	if _, err := store.changePolicy(context.Background(), tenant, "publish-room-1", strings.Repeat("3", 64), publicationChange{Operation: "publish", ID: f.GroupID, Revision: 1}, nil); err != nil {
		t.Fatal(err)
	}
	return f
}
