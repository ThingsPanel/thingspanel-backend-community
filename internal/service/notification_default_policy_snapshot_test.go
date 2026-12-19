package service

import (
	"context"
	"encoding/json"
	"errors"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"net/http"
	"net/http/httptest"
	"os"
	"project/pkg/global"
	"strings"
	"testing"

	"project/internal/dal"
)

func TestDefaultPolicyReadinessRechecksPublishedCoreSnapshot(t *testing.T) {
	openSourceCompatPGFixture(t)
	const tenantID = "tenant-default-snapshot"
	const nativeID = "native-default-snapshot"
	key := seedDefaultSnapshotRoute(t, tenantID, nativeID, 7)
	if _, err := dal.SetTenantDefaultPolicy(context.Background(), key.DeploymentID, tenantID, nativeID, key.LegacyGroup, 0); err != nil {
		t.Fatalf("seed tenant default: %v", err)
	}

	groupEnabled, instanceEnabled, pluginEnabled := true, true, true
	var snapshotCalls int
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || !strings.HasPrefix(r.URL.Path, sourceGroupSnapshotPath) {
			t.Errorf("unexpected Core fixture request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		snapshotCalls++
		writeNativePublishSnapshotFixtureWithTargets(w, r, groupEnabled, instanceEnabled, pluginEnabled)
	}))
	defer server.Close()
	bridge := testSourceBridge(t, server)
	defer bridge.Close()
	SetActiveSourceBridge(bridge)
	t.Cleanup(func() { SetActiveSourceBridge(nil) })

	ready, err := GetTenantDefaultPolicy(context.Background(), tenantID)
	if err != nil || ready.Selected == nil || !ready.Selected.Ready || len(ready.AvailablePolicies) != 1 || snapshotCalls < 2 {
		t.Fatalf("enabled exact Core snapshot should be ready and available: view=%+v calls=%d err=%v", ready, snapshotCalls, err)
	}

	for _, disabled := range []struct {
		name     string
		group    bool
		instance bool
		plugin   bool
	}{
		{name: "group", group: false, instance: true, plugin: true},
		{name: "instance", group: true, instance: false, plugin: true},
		{name: "plugin", group: true, instance: true, plugin: false},
	} {
		t.Run(disabled.name, func(t *testing.T) {
			groupEnabled, instanceEnabled, pluginEnabled = disabled.group, disabled.instance, disabled.plugin
			view, err := GetTenantDefaultPolicy(context.Background(), tenantID)
			if err != nil || view.Selected == nil || view.Selected.Ready || view.Selected.Status != "unavailable" || len(view.AvailablePolicies) != 0 {
				t.Fatalf("disabled Core %s remained ready: view=%+v err=%v", disabled.name, view, err)
			}
		})
	}
}

func TestSetDefaultPolicyRejectsCurrentlyDisabledCoreTarget(t *testing.T) {
	openSourceCompatPGFixture(t)
	const tenantID = "tenant-default-put-snapshot"
	const nativeID = "native-default-put-snapshot"
	key := seedDefaultSnapshotRoute(t, tenantID, nativeID, 3)

	instanceEnabled := false
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || !strings.HasPrefix(r.URL.Path, sourceGroupSnapshotPath) {
			t.Errorf("unexpected Core fixture request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		writeNativePublishSnapshotFixtureWithTargets(w, r, true, instanceEnabled, true)
	}))
	defer server.Close()
	bridge := testSourceBridge(t, server)
	defer bridge.Close()
	SetActiveSourceBridge(bridge)
	t.Cleanup(func() { SetActiveSourceBridge(nil) })

	if _, err := SetTenantDefaultPolicy(context.Background(), tenantID, nativeID, 0); err != ErrDefaultPolicyInvalid {
		t.Fatalf("disabled instance target should be rejected before default pointer write, got %v", err)
	}
	selected, _, err := dal.GetTenantDefaultPolicy(context.Background(), key.DeploymentID, tenantID)
	if err != nil || selected.Version != 0 || selected.NativeGroupID != nil {
		t.Fatalf("failed target validation wrote default policy: record=%+v err=%v", selected, err)
	}

	instanceEnabled = true
	view, err := SetTenantDefaultPolicy(context.Background(), tenantID, nativeID, 0)
	if err != nil || view.Version != 1 || view.Selected == nil || !view.Selected.Ready {
		t.Fatalf("enabled Core target should permit default selection: view=%+v err=%v", view, err)
	}
}

func seedDefaultSnapshotRoute(t *testing.T, tenantID, nativeID string, revision int64) dal.SourceRouteKey {
	t.Helper()
	key := dal.SourceRouteKey{DeploymentID: "deployment-test", TenantID: tenantID,
		LegacyGroup: deterministicNativeAliasID("deployment-test", tenantID, nativeID)}
	if err := dal.EnsureNativePublishAlias(context.Background(), key, key.LegacyGroup, "default snapshot fixture"); err != nil {
		t.Fatalf("create native publish alias: %v", err)
	}
	if _, _, err := dal.ActivateNativePublishRoute(context.Background(), key, nativeID, "default snapshot fixture", revision, 0, "default-snapshot-fixture-projection"); err != nil {
		t.Fatalf("activate native publish route: %v", err)
	}
	return key
}

func TestDefaultPolicyPurposeUsesExactSnapshot(t *testing.T) {
	for _, tc := range []struct {
		name, purpose, tenant string
		ready                 bool
	}{
		{"legacy", "", "tenant-a", true}, {"alarm", "alarm", "tenant-a", true}, {"direct", "direct", "tenant-a", true},
		{"foreign", "direct", "tenant-b", false}, {"unknown", "other", "tenant-a", false}, {"missing", "", "tenant-a", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fixture := httptest.NewRecorder()
				writeNativePublishSnapshotFixture(fixture, r, true)
				var body sourceGroupSnapshotEnvelope
				if err := json.Unmarshal(fixture.Body.Bytes(), &body); err != nil {
					t.Error(err)
					return
				}
				body.Data.TenantID = tc.tenant
				body.Data.Group.EventType = tc.purpose
				if tc.name != "legacy" {
					body.Data.Group.Bindings[0].ContentBinding = json.RawMessage(`{"kind":"templateVersion","templateVersionId":"v-7"}`)
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(body)
			}))
			defer server.Close()
			bridge := testSourceBridge(t, server)
			defer bridge.Close()
			got := checkedPolicySummary(context.Background(), bridge, "tenant-a", dal.NativePublishState{NativeGroupID: "group", LegacyGroupID: "alias", Published: true, Enabled: true, Engine: "encore", GroupRevision: 7})
			if got.Ready != tc.ready || got.Ready && got.EventType != tc.purpose || !got.Ready && got.EventType != "" {
				t.Fatalf("unexpected summary: %+v", got)
			}
		})
	}
}

func TestDefaultPolicyPurposeLocalPostgres(t *testing.T) {
	if os.Getenv("NOTIFICATION_POLICY_TEMP_TEST") != "1" {
		t.Skip("opt in to local PostgreSQL temporary tables")
	}
	db, err := gorm.Open(postgres.Open("host=/tmp port=5432 dbname=postgres sslmode=disable search_path=pg_temp"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	pool.SetMaxOpenConns(1)
	defer pool.Close()
	prev := global.DB
	global.DB = db
	defer func() { global.DB = prev }()
	ctx := context.Background()
	key := nativePublishRouteKey("deployment-test", "tenant-a", "native")
	for _, ddl := range []string{
		"CREATE TEMP TABLE notification_groups (id text,tenant_id text,notification_type text,status text,name text)",
		"CREATE TEMP TABLE notification_source_group_routes (source_deployment_id text,tenant_id text,legacy_group_id text,engine text,notification_group_id text,bound_notification_group_id text,group_revision bigint,route_version bigint)",
		"CREATE TEMP TABLE notification_tenant_default_policies(source_deployment_id text,tenant_id text,native_group_id text,alias_group_id text,group_revision bigint,version bigint,updated_at timestamptz,PRIMARY KEY(source_deployment_id,tenant_id))",
	} {
		if err = db.Exec(ddl).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err = db.Exec("INSERT INTO notification_groups VALUES (?, 'tenant-a','ENCORE','OPEN','fixture')", key.LegacyGroup).Error; err != nil {
		t.Fatal(err)
	}
	if err = db.Exec("INSERT INTO notification_source_group_routes VALUES ('deployment-test','tenant-a',?,'encore','native','native',7,1)", key.LegacyGroup).Error; err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fixture := httptest.NewRecorder()
		writeNativePublishSnapshotFixture(fixture, r, true)
		var body sourceGroupSnapshotEnvelope
		if err := json.Unmarshal(fixture.Body.Bytes(), &body); err != nil {
			t.Error(err)
			return
		}
		body.Data.Group.EventType = "direct"
		body.Data.Group.Bindings[0].ContentBinding = json.RawMessage(`{"kind":"templateVersion","templateVersionId":"v-7"}`)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(body)
	}))
	defer server.Close()
	bridge := testSourceBridge(t, server)
	defer bridge.Close()
	old := currentSourceBridge()
	SetActiveSourceBridge(bridge)
	defer SetActiveSourceBridge(old)
	if _, err = SetTenantDefaultPolicy(ctx, "tenant-a", "native", 0); !errors.Is(err, ErrDefaultPolicyInvalid) {
		t.Fatalf("direct accepted: %v", err)
	}
	if _, err = dal.SetCheckedTenantDefaultPolicy(ctx, key.DeploymentID, key.TenantID, "native", key.LegacyGroup, 0, 6); !errors.Is(err, dal.ErrDefaultPolicyConflict) {
		t.Fatal(err)
	}
	if _, err = dal.SetTenantDefaultPolicy(ctx, key.DeploymentID, key.TenantID, "native", key.LegacyGroup, 0); err != nil {
		t.Fatal(err)
	}
	view, err := GetTenantDefaultPolicy(ctx, "tenant-a")
	if err != nil || view.Selected == nil || view.Selected.Ready || view.Selected.EventType != "direct" || len(view.AvailablePolicies) != 1 || !view.AvailablePolicies[0].Ready || view.AvailablePolicies[0].EventType != "direct" {
		t.Fatal(view, err)
	}
	if _, _, err = dal.ActivateNativePublishRouteForPurpose(ctx, key, "native", "fixture", 8, 1, "projection-key", "direct"); !errors.Is(err, dal.ErrSourceRouteConflict) {
		t.Fatal(err)
	}
	if _, err = SetTenantDefaultPolicy(ctx, "tenant-a", "", 1); err != nil {
		t.Fatal(err)
	}
	if err = dal.CheckDirectPolicyDefault(ctx, key, "native"); err != nil {
		t.Fatal(err)
	}
}
