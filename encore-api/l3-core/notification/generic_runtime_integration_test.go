package notification

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"encore.app/l3-core/notification/contract"
)

// TestSignedGenericWorker requires an isolated installer with a signed
// release. The account explicitly selects the offline simulation mode.
func TestSignedGenericWorker(t *testing.T) {
	if os.Getenv("NOTIFICATION_INSTALL_SOCKET") == "" || os.Getenv("GENERIC_LOOPBACK_FIXTURE") != "1" {
		t.Skip("isolated installer with loopback package required")
	}
	ctx := context.Background()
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
			t.Fatalf("%s %s status=%d want=%d body=%.300s", method, path, got.Code, status, got.Body.String())
		}
		if strings.Contains(got.Body.String(), "test-secret") || strings.Contains(got.Body.String(), "access_token=fake") {
			t.Fatal("secret exposed")
		}
		return got
	}
	install := "/api/v2/notification-plugin-installations"
	selection := installSelection{os.Getenv("TEST_PLUGIN_ID"), "1.0.0"}
	check("POST", install, tenantToken, "deny-install", selection, 403)
	check("GET", "/api/v2/notification-plugin-catalog", adminToken, "", nil, 200)
	check("POST", install, adminToken, "fixture-install", selection, 200)
	check("POST", install, adminToken, "fixture-install", selection, 200)
	check("GET", "/api/v2/notification-plugin-catalog?progress=1", tenantToken, "", nil, 403)
	statusReply := check("GET", "/api/v2/notification-plugin-catalog?progress=1", adminToken, "", nil, 200)
	if !strings.Contains(statusReply.Body.String(), `"stage":"routed"`) {
		t.Fatal("missing progress")
	}
	plugins, err := store.ListPlatformPlugins(ctx)
	if err != nil || len(plugins) != 1 || plugins[0].PluginID != selection.ID {
		t.Fatal("expected one generic registration")
	}
	id := plugins[0].ID
	path := "/api/v2/notification-plugins/" + id
	{
		check("GET", path, tenantToken, "", nil, 404)
	}
	grant := contract.PluginGrantUpdate{PluginRegistrationID: id, TenantID: "tenant-target", Enabled: true}
	{
		check("PUT", "/api/v2/notification-plugin-grants", adminToken, "fixture-grant", grant, 201)
	}
	check("GET", path, tenantToken, "", nil, 200)
	check("GET", path, installerToken, "", nil, 404)
	accounts := "/api/v2/platform/notification-tenants/tenant-target/notification-instances"
	channel := contract.ChannelIM
	if strings.HasSuffix(selection.ID, ".phone") {
		channel = contract.ChannelSMS
	}
	account := contract.InstanceCreate{PluginRegistrationID: id, Name: "Offline", Channel: channel, Config: json.RawMessage(`{"mode":"simulate","token":"test-secret"}`), ProviderIdentity: map[string]string{}}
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
	text := "fixture message"
	submission := contract.NotificationSubmit{Source: contract.SourceRef{Type: "test", ID: "fixture"}, ExpiresAt: time.Now().UTC().Add(10 * time.Minute).Format(time.RFC3339), Deliveries: []contract.SubmitDelivery{{InstanceID: instance.ID, Recipient: contract.Recipient{Kind: "chat_id", Address: "default"}, Content: contract.Content{Kind: "text", Text: &text}}}}

	if channel == contract.ChannelSMS {
		submission.Deliveries[0].Recipient = contract.Recipient{Kind: "phone", Address: "13800000000"}
		submission.Deliveries[0].Content = contract.Content{Kind: "template", Template: &contract.TemplateContent{ID: "offline", Params: map[string]json.RawMessage{"value": json.RawMessage(`"alarm"`)}}}
	}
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
	if cycle.Claimed != 1 || status != "accepted" {
		t.Fatalf("cycle=%+v status=%s", cycle, status)
	}

	var providerID string
	if err := store.db.QueryRowContext(ctx, `SELECT provider_message_id FROM notification_deliveries WHERE id=$1`, accepted.DeliveryIDs[0]).Scan(&providerID); err != nil || !strings.HasPrefix(providerID, "simulated-") {
		t.Fatalf("missing simulated call: %s %v", providerID, err)
	}
	if replay := submit(tenantToken, "fixture-submit", true); replay.DeliveryIDs[0] != accepted.DeliveryIDs[0] {
		t.Fatal("duplicate delivery")
	}
	const tenant = "tenant-target"
	const deployment = "fixture-offline"
	recipient, _ := json.Marshal(recipientBinding{Kind: "literal", Recipient: &submission.Deliveries[0].Recipient})
	content := json.RawMessage(`{"kind":"text","title":"Offline","text":"{{text}}"}`)
	if channel == contract.ChannelSMS {
		content = json.RawMessage(`{"kind":"template","templateId":"offline","locale":"zh-CN","paramsMapping":{"value":"text"}}`)
	}
	policy := contract.GroupCreate{Name: "Offline alarms", Enabled: true, Bindings: []contract.GroupBinding{{BindingID: "binding-1", InstanceID: instance.ID, RecipientSource: recipient, ContentBinding: content}}}
	if fields := validateGroupCreate(ctx, store, tenant, policy); len(fields) > 0 {
		t.Fatalf("invalid policy: %+v", fields)
	}
	group, err := store.CreateGroup(ctx, tenant, "fixture-policy-create", strings.Repeat("a", 64), policy)
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.RegisterGroupProjection(ctx, SourceProjectionPrincipal{DeploymentID: deployment, TenantIDs: []string{tenant}}, contract.SourceGroupProjectionRequest{SourceDeploymentID: deployment, TenantID: tenant, LegacyGroupID: "fixture", NotificationGroupID: group.ID, GroupRevision: group.Revision})
	if err != nil {
		t.Fatal(err)
	}
	planner := SourceResolver{Groups: store, Projections: store, ValidateTarget: validator.Validate}
	for _, phase := range []string{"trigger", "recovery"} {
		event := contract.SourceEventV1{SchemaVersion: "1.0", SourceDeploymentID: deployment, SourceEventID: "water-" + phase, ActionID: "send-" + phase, TenantID: tenant, NotificationGroupID: group.ID, GroupRevision: group.Revision, OccurredAt: time.Now().UTC().Format(time.RFC3339), ExpiresAt: submission.ExpiresAt, Payload: contract.SourceEventPayload{Subject: "Water", Text: phase}}
		plan, err := planner.PlanSourceEvent(ctx, tenant, event)
		if err != nil || plan.BlockedReason != "" || len(plan.Deliveries) != 1 {
			t.Fatalf("%s plan blocked %s %v", phase, plan.BlockedReason, err)
		}
		for n := 0; n < 2; n++ {
			result, err := store.AcceptSourcePlan(ctx, tenant, "fixture-source-"+phase, strings.Repeat("b", 64), plan)
			if err != nil || len(result.DeliveryIDs) != 1 {
				t.Fatalf("%s intake %v", phase, err)
			}
			cycle, err := worker.RunOnce(ctx)
			if err != nil || cycle.Claimed != 1-n {
				t.Fatalf("%s replay %d: %+v %v", phase, n, cycle, err)
			}
			var mock bool
			if err := store.db.QueryRowContext(ctx, `SELECT simulated AND dispatch_status='accepted' AND provider_message_id LIKE 'simulated-%' FROM notification_deliveries WHERE tenant_id=$1 AND id=$2`, tenant, result.DeliveryIDs[0]).Scan(&mock); err != nil || !mock {
				t.Fatalf("%s missing simulation: %v", phase, err)
			}
		}
		t.Log(phase, "simulated once")
	}
	policy.Enabled = false
	if _, err = store.UpdateGroup(ctx, tenant, group.ID, "fixture-policy-stop", strings.Repeat("c", 64), contract.GroupUpdate{ExpectedVersion: group.Version, GroupCreate: policy}); err != nil {
		t.Fatal(err)
	}
	check("POST", install, adminToken, "fixture-upgrade", installSelection{selection.ID, "1.1.0"}, 200)
	check("POST", install, adminToken, "fixture-rollback", selection, 200)
	plugins, err = store.ListPlatformPlugins(ctx)
	if err != nil || len(plugins) != 1 || plugins[0].ID != id || plugins[0].PluginVersion != selection.Version {
		t.Fatal("rollback changed registration")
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
	if cycle, err := worker.RunOnce(ctx); err != nil || cycle.Claimed != 0 {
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
	{
		check("POST", install, adminToken, "fixture-install", selection, 409)
	}
}
