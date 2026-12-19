package notification

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"encore.app/l3-core/notification/contract"
)

// TestInstalledDingTalkWorker requires an isolated installer with the test-only
// adapter package. The provider endpoint is a loopback HTTP fixture.
func TestInstalledDingTalkWorker(t *testing.T) {
	if os.Getenv("NOTIFICATION_INSTALL_SOCKET") == "" || os.Getenv("DINGTALK_LOOPBACK_FIXTURE") != "1" {
		t.Skip("isolated installer with loopback package required")
	}
	ctx := context.Background()
	listener, err := net.Listen("tcp", "127.0.0.1:45879")
	if err != nil {
		t.Fatal(err)
	}
	var cloudCalls atomic.Int32
	cloud := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cloudCalls.Add(1)
		var body struct{ Text struct{ Content string } }
		if r.Method != "POST" || r.URL.Path != "/robot/send" || r.URL.Query().Get("access_token") != "fake" || r.URL.Query().Get("sign") == "" || json.NewDecoder(r.Body).Decode(&body) != nil || body.Text.Content != "fixture message" {
			t.Error("unexpected DingTalk request")
		}
		fmt.Fprint(w, `{"errcode":0,"errmsg":"ok"}`)
	}))
	cloud.Listener.Close()
	cloud.Listener = listener
	cloud.Start()
	defer cloud.Close()
	const jwtKey = "fixture-plugin-grant-jwt-key"
	t.Setenv("TP_JWT_KEY", jwtKey)
	t.Setenv("TP_AUTH_MODE", "legacy-jwt")
	store, _ := newMigratedTestStore(t)
	privacyPath := filepath.Join(t.TempDir(), "infra.json")
	if err := os.WriteFile(privacyPath, []byte(`{"log_config":"info"}`), 0600); err != nil {
		t.Fatal("write privacy fixture")
	}
	env := []byte("ENCORE_INFRA_CONFIG_PATH=" + privacyPath + "\x00NOTIFICATION_ENCORE_INFRA_CONFIG_PATH=" + privacyPath + "\x00")
	privacy, err := newPrivacyGuard(func() ([]byte, error) { return env, nil }, "linux")
	if err != nil {
		t.Fatal("construct privacy fixture")
	}
	pluginHTTP, err := NewSafePluginClient(PluginHTTPOptions{TestMode: true, AllowHTTPTestOrigin: true})
	if err != nil {
		t.Fatal("construct plugin client")
	}
	directory := pluginGrantDirectoryFixture{"tenant-target": true}
	service, err := NewManagementService(store, store, store, store, store, validationSessionFixture{}, pluginHTTP, newTestSnapshotProtector(), privacy, ManagementOptions{
		TestMode: true, AllowHTTPTestOrigin: true, TenantDirectory: directory,
	})
	if err != nil {
		t.Fatalf("construct management service: %v", err)
	}
	validator := &TargetValidator{Instances: store, Plugins: store}
	core := &Core{Store: store, ValidateTarget: validator.Validate}
	handler := &NotificationHTTPHandler{Verifier: service, Core: core, Store: store, Management: NewManagementHTTPHandler(service), Ready: privacy.Check}
	adminToken := makePluginGrantToken(jwtKey, "platform-admin", "platform-admin-tenant", "SYS_ADMIN")
	tenantToken := makePluginGrantToken(jwtKey, "tenant-admin", "tenant-target", "TENANT_ADMIN")
	installerToken := makePluginGrantToken(jwtKey, "installer-admin", "platform-admin-tenant", "TENANT_ADMIN")
	request := func(method, target, bearer, idempotencyKey string, body any) *httptest.ResponseRecorder {
		t.Helper()
		var encoded []byte
		if body != nil {
			encoded, err = json.Marshal(body)
			if err != nil {
				t.Fatalf("marshal request: %v", err)
			}
		}
		req := httptest.NewRequest(method, target, bytes.NewReader(encoded))
		req.Header.Set("Authorization", "Bearer "+bearer)
		if idempotencyKey != "" {
			req.Header.Set("Idempotency-Key", idempotencyKey)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		return response
	}

	check := func(method, path, token, key string, body any, status int) *httptest.ResponseRecorder {
		t.Helper()
		got := request(method, path, token, key, body)
		if got.Code != status {
			t.Fatalf("%s %s status=%d want=%d", method, path, got.Code, status)
		}
		if strings.Contains(got.Body.String(), "test-secret") || strings.Contains(got.Body.String(), "access_token=fake") {
			t.Fatal("secret exposed")
		}
		return got
	}
	install := "/api/v2/notification-plugin-installations"
	selection := installSelection{"thingspanel.dingtalk", "1.0.1"}
	check("POST", install, tenantToken, "deny-install", selection, 403)
	ui := os.Getenv("NOTIFICATION_KIT_UI")
	if ui != "" {
		server := httptest.NewServer(handler)
		defer server.Close()
		cmd := exec.Command(filepath.Join(ui, "node_modules/.bin/vitest"), "run", "--no-cache", "src/__tests__/unit/notification-plugins-page.test.ts", "-t", "installs and grants against")
		cmd.Dir = ui
		cmd.Env = append(os.Environ(), "KIT_HTTP_ORIGIN="+server.URL, "KIT_ADMIN_TOKEN="+adminToken)
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("UI installation: %v %s", err, strings.ReplaceAll(string(output), adminToken, "[redacted]"))
		}
		t.Log("resource center installed and granted through local HTTP")
	}
	check("POST", install, adminToken, "fixture-install", selection, 200)
	check("POST", install, adminToken, "fixture-install", selection, 200)
	plugins, err := store.ListPlatformPlugins(ctx)
	if err != nil || len(plugins) != 1 || plugins[0].PluginID != selection.ID {
		t.Fatal("expected one DingTalk registration")
	}
	id := plugins[0].ID
	path := "/api/v2/notification-plugins/" + id
	if ui == "" {
		check("GET", path, tenantToken, "", nil, 404)
	}
	grant := contract.PluginGrantUpdate{PluginRegistrationID: id, TenantID: "tenant-target", Enabled: true}
	if ui == "" {
		check("PUT", "/api/v2/notification-plugin-grants", adminToken, "fixture-grant", grant, 201)
	}
	check("GET", path, tenantToken, "", nil, 200)
	check("GET", path, installerToken, "", nil, 404)
	accounts := "/api/v2/platform/notification-tenants/tenant-target/notification-instances"
	account := contract.InstanceCreate{PluginRegistrationID: id, Name: "北站值班群", Channel: contract.ChannelIM, Config: json.RawMessage(`{"webhook":"https://oapi.dingtalk.com/robot/send?access_token=fake","secret":"test-secret"}`), ProviderIdentity: map[string]string{}}
	check("POST", accounts, tenantToken, "deny-create", account, 403)
	created := check("POST", accounts, adminToken, "fixture-create", account, 201)
	var envelope contract.Envelope[contract.InstanceView]
	if err := json.Unmarshal(created.Body.Bytes(), &envelope); err != nil || envelope.Data.ID == "" {
		t.Fatal("account not created")
	}
	instance := envelope.Data
	check("POST", accounts+"/validate", adminToken, "", contract.InstanceValidate{InstanceID: &instance.ID, ExpectedVersion: &instance.Version, ConfigPatch: json.RawMessage(`{}`)}, 200)
	enabled := true
	check("PUT", accounts+"/"+instance.ID, adminToken, "fixture-enable", contract.InstanceUpdate{ExpectedVersion: instance.Version, Enabled: &enabled}, 200)
	check("GET", "/api/v2/notification-instances/"+instance.ID, tenantToken, "", nil, 200)
	check("GET", "/api/v2/notification-instances/"+instance.ID, installerToken, "", nil, 404)
	if cloudCalls.Load() != 0 {
		t.Fatal("unexpected delivery before tenant submission")
	}
	text := "fixture message"
	submission := contract.NotificationSubmit{Source: contract.SourceRef{Type: "test", ID: "fixture"}, ExpiresAt: time.Now().UTC().Add(10 * time.Minute).Format(time.RFC3339), Deliveries: []contract.SubmitDelivery{{InstanceID: instance.ID, Recipient: contract.Recipient{Kind: "chat_id", Address: "default"}, Content: contract.Content{Kind: "text", Text: &text}}}}

	submit := func(token, key string, allowed bool) contract.AcceptedData {
		t.Helper()
		res := request("POST", "/api/v2/notifications", token, key, submission)
		if !allowed {
			if res.Code < 400 || res.Code >= 500 {
				t.Fatalf("%s unexpected denial status %d", key, res.Code)
			}
			return contract.AcceptedData{}
		}
		var out contract.Envelope[contract.AcceptedData]
		if res.Code != 202 || json.Unmarshal(res.Body.Bytes(), &out) != nil || len(out.Data.DeliveryIDs) != 1 {
			t.Fatalf("%s status %d: expected single accepted delivery", key, res.Code)
		}
		return out.Data
	}
	submit(installerToken, "fixture-denied", false)
	accepted := submit(tenantToken, "fixture-submit", true)
	worker, err := NewWorker(WorkerOptions{Store: store, Sender: &InstancePluginSender{Client: pluginHTTP, Runtimes: store}, Concurrency: 1, BatchSize: 1, PluginTimeout: time.Second * 3, FinishTimeout: time.Second * 3, LeaseFor: time.Second * 10})
	if err != nil {
		t.Fatal(err)
	}
	cycle, err := worker.RunOnce(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var status string
	if err := store.db.QueryRowContext(ctx, `SELECT dispatch_status FROM notification_deliveries WHERE tenant_id=$1 AND id=$2`, "tenant-target", accepted.DeliveryIDs[0]).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if cycle.Claimed != 1 || status != "accepted" || cloudCalls.Load() != 1 {
		t.Fatalf("cycle=%+v status=%s calls=%d", cycle, status, cloudCalls.Load())
	}

	grant.Enabled = false
	grant.ExpectedVersion = 1
	check("PUT", "/api/v2/notification-plugin-grants", adminToken, "fixture-revoke", grant, 200)
	submit(tenantToken, "fixture-revoked", false)
	grant.Enabled = true
	grant.ExpectedVersion = 2
	check("PUT", "/api/v2/notification-plugin-grants", adminToken, "fixture-regrant", grant, 200)
	submit(tenantToken, "fixture-queued", true)
	check("PUT", path, adminToken, "fixture-stop", contract.PluginUpdate{ExpectedVersion: plugins[0].Version}, 200)
	submit(tenantToken, "fixture-disabled", false)
	if cycle, err := worker.RunOnce(ctx); err != nil || cycle.Claimed != 0 || cloudCalls.Load() != 1 {
		t.Fatalf("disabled plugin claimed work: %+v %v", cycle, err)
	}

	check("POST", uninstallPath, tenantToken, "deny-uninstall", selection, 403)
	check("POST", uninstallPath, adminToken, "deny-builtin", installSelection{"thingspanel.smtp", "1.0.1"}, 400)
	blocked := func(reason string) {
		t.Helper()
		got := check("POST", uninstallPath, adminToken, "fixture-uninstall", selection, 409)
		if !strings.Contains(got.Body.String(), reason) {
			t.Fatalf("wanted %s: %s", reason, got.Body.String())
		}
	}
	blocked("plugin_active_instances")
	enabled = false
	check("PUT", accounts+"/"+instance.ID, adminToken, "fixture-disable-account", contract.InstanceUpdate{ExpectedVersion: 2, Enabled: &enabled}, 200)
	blocked("plugin_active_grants")
	grant.Enabled = false
	grant.ExpectedVersion = 3
	check("PUT", "/api/v2/notification-plugin-grants", adminToken, "fixture-final-revoke", grant, 200)
	blocked("plugin_in_use")
	if _, err := store.db.ExecContext(ctx, `UPDATE notification_deliveries SET dispatch_status='failed' WHERE dispatch_status='queued'`); err != nil {
		t.Fatal(err)
	}
	check("POST", uninstallPath, adminToken, "fixture-uninstall", selection, 200)
	check("GET", path, adminToken, "", nil, 404)
	if rows, err := store.ListInstances(ctx, "tenant-target"); err != nil || len(rows) != 0 {
		t.Fatal("archived account visible", err)
	}
	if err := store.db.QueryRowContext(ctx, `SELECT dispatch_status FROM notification_deliveries WHERE tenant_id=$1 AND id=$2`, "tenant-target", accepted.DeliveryIDs[0]).Scan(&status); err != nil || status != "accepted" {
		t.Fatal("delivery history lost", err)
	}
	if ui == "" {
		check("POST", install, adminToken, "fixture-install", selection, 409)
	}
	check("POST", install, adminToken, "fixture-reinstall", selection, 200)
	check("POST", uninstallPath, adminToken, "fixture-uninstall", selection, 200)
	rows, err := store.ListPlatformPlugins(ctx)
	if err != nil || len(rows) != 1 || rows[0].ID == id || !rows[0].Enabled {
		t.Fatal("expected a single new registration", err)
	}
	blockedNew := check("POST", uninstallPath, adminToken, "fixture-uninstall-new", selection, 409)
	if !strings.Contains(blockedNew.Body.String(), "plugin_enabled") {
		t.Fatal("expected enabled blocker")
	}
	check("GET", "/api/v2/notification-plugins/"+rows[0].ID, tenantToken, "", nil, 404)
}
