package notification

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"encore.app/l3-core/notification/contract"
)

type groupHTTPTestStore struct {
	groups        map[string]contract.GroupView
	tenantByID    map[string]string
	replays       map[string]ManagementReplay
	replayFound   bool
	createCalls   int
	updateCalls   int
	expectedRoute *int64
	lastTenant    string

	instance contract.InstanceView
	plugin   contract.PluginView
}

func newGroupHTTPTestStore() *groupHTTPTestStore {
	return &groupHTTPTestStore{
		groups: map[string]contract.GroupView{}, tenantByID: map[string]string{}, replays: map[string]ManagementReplay{},
		instance: contract.InstanceView{ID: "instance-1", PluginRegistrationID: "plugin-1", Channel: contract.ChannelSMS, Enabled: true},
		plugin: contract.PluginView{ID: "plugin-1", Enabled: true, Manifest: contract.PluginManifestSummary{
			Channels: []contract.Channel{contract.ChannelSMS}, ContentModes: []string{"text"},
			RecipientSchema: json.RawMessage(`{"type":"object","required":["kind","address"],"properties":{"kind":{"const":"phone"},"address":{"type":"string"}}}`),
		}},
	}
}

func (s *groupHTTPTestStore) CreateGroup(_ context.Context, tenant, _, _ string, request contract.GroupCreate) (contract.GroupView, error) {
	s.createCalls++
	view := contract.GroupView{ID: "group-new", Name: request.Name, Enabled: request.Enabled, Bindings: request.Bindings, Version: 1, Revision: 1, MigrationState: "native"}
	s.groups[view.ID], s.tenantByID[view.ID] = view, tenant
	return view, nil
}

func (s *groupHTTPTestStore) UpdateGroup(_ context.Context, tenant, id, _, _ string, request contract.GroupUpdate) (contract.GroupView, error) {
	s.updateCalls++
	s.expectedRoute = request.ExpectedRouteVersion
	if s.tenantByID[id] != tenant {
		return contract.GroupView{}, storeErr(StoreErrorNotFound)
	}
	view := s.groups[id]
	view.Name, view.Enabled, view.Bindings = request.Name, request.Enabled, request.Bindings
	view.Version, view.Revision = view.Version+1, view.Revision+1
	s.groups[id] = view
	return view, nil
}

func (s *groupHTTPTestStore) GetGroup(_ context.Context, tenant, id string) (contract.GroupView, error) {
	s.lastTenant = tenant
	if s.tenantByID[id] != tenant {
		return contract.GroupView{}, storeErr(StoreErrorNotFound)
	}
	return s.groups[id], nil
}

func (s *groupHTTPTestStore) GetGroupRevision(_ context.Context, tenant, id string, _ int64) (contract.GroupView, error) {
	if s.tenantByID[id] != tenant {
		return contract.GroupView{}, storeErr(StoreErrorNotFound)
	}
	return s.groups[id], nil
}

func (s *groupHTTPTestStore) ListGroups(_ context.Context, tenant string) ([]contract.GroupView, error) {
	s.lastTenant = tenant
	items := make([]contract.GroupView, 0)
	for id, group := range s.groups {
		if s.tenantByID[id] == tenant {
			items = append(items, group)
		}
	}
	return items, nil
}

func (s *groupHTTPTestStore) FindManagementReplay(_ context.Context, tenant, operation, key, _ string) (ManagementReplay, bool, error) {
	s.lastTenant = tenant
	if s.replayFound {
		return s.replays[operation+":"+key], true, nil
	}
	return ManagementReplay{}, false, nil
}

func (s *groupHTTPTestStore) GetInstance(_ context.Context, _, id string) (contract.InstanceView, error) {
	if id != s.instance.ID {
		return contract.InstanceView{}, storeErr(StoreErrorNotFound)
	}
	return s.instance, nil
}

func (s *groupHTTPTestStore) GetPlugin(_ context.Context, _, id string) (contract.PluginView, error) {
	if id != s.plugin.ID {
		return contract.PluginView{}, storeErr(StoreErrorNotFound)
	}
	return s.plugin, nil
}

func TestGroupCreateReplaysBeforeCurrentBindingValidation(t *testing.T) {
	store := newGroupHTTPTestStore()
	store.groups["group-1"] = contract.GroupView{ID: "group-1", Name: "Original", Enabled: false, Bindings: []contract.GroupBinding{}, Version: 1, Revision: 1, MigrationState: "native"}
	store.tenantByID["group-1"] = "tenant-1"
	store.replayFound = true
	store.replays["group.create:group-create-key"] = ManagementReplay{ResourceType: "group", ResourceID: "group-1", Version: 1}
	body := `{"name":"Changed but currently invalid","enabled":true,"bindings":[]}`
	request := httptest.NewRequest(http.MethodPost, "/api/v2/notification-groups", strings.NewReader(body))
	request.Header.Set("Idempotency-Key", "group-create-key")
	response := httptest.NewRecorder()

	serveNotificationGroupRoutes(response, request, UserPrincipal{TenantID: "tenant-1", UserID: "admin", Scopes: []string{"notification:manage"}}, store)

	if response.Code != http.StatusCreated || store.createCalls != 0 {
		t.Fatalf("replay status/calls = %d/%d, want 201/0: %s", response.Code, store.createCalls, response.Body.String())
	}
	if !strings.Contains(response.Body.String(), `"id":"group-1"`) {
		t.Fatalf("replay did not return original group: %s", response.Body.String())
	}
}

func TestGroupHTTPRejectsSourceMappingAndRequiresNotificationManage(t *testing.T) {
	store := newGroupHTTPTestStore()
	body := `{"name":"group","enabled":false,"bindings":[],"sourceMapping":{}}`
	request := httptest.NewRequest(http.MethodPost, "/api/v2/notification-groups", strings.NewReader(body))
	request.Header.Set("Idempotency-Key", "group-create-key")
	response := httptest.NewRecorder()
	serveNotificationGroupRoutes(response, request, UserPrincipal{TenantID: "tenant-1", UserID: "reader", Scopes: []string{"notification:read"}}, store)
	if response.Code != http.StatusForbidden || store.createCalls != 0 {
		t.Fatalf("missing manage scope status/calls = %d/%d", response.Code, store.createCalls)
	}

	response = httptest.NewRecorder()
	request = httptest.NewRequest(http.MethodPost, "/api/v2/notification-groups", strings.NewReader(body))
	request.Header.Set("Idempotency-Key", "group-create-key")
	serveNotificationGroupRoutes(response, request, UserPrincipal{TenantID: "tenant-1", UserID: "admin", Scopes: []string{"notification:manage"}}, store)
	if response.Code != http.StatusBadRequest || store.createCalls != 0 {
		t.Fatalf("sourceMapping was not rejected as an unknown wire field: status/calls=%d/%d body=%s", response.Code, store.createCalls, response.Body.String())
	}
}

func TestGroupSaveChecksPublicationPermission(t *testing.T) {
	store := newGroupHTTPTestStore()
	for _, tc := range []struct {
		admin   bool
		version string
		code    int
	}{{false, "0", 403}, {true, "-1", 400}, {true, "0", 201}} {
		user := UserPrincipal{TenantID: "tenant-1", UserID: "user", Scopes: []string{"notification:manage"}}
		if tc.admin {
			user.Roles = []string{"TENANT_ADMIN"}
		}
		body := `{"name":"group","enabled":false,"bindings":[],"expectedRouteVersion":` + tc.version + `}`
		request := httptest.NewRequest(http.MethodPost, "/api/v2/notification-groups", strings.NewReader(body))
		request.Header.Set("Idempotency-Key", "group-create-active")
		response := httptest.NewRecorder()
		serveNotificationGroupRoutes(response, request, user, store)
		if response.Code != tc.code {
			t.Fatalf("status %d want %d: %s", response.Code, tc.code, response.Body.String())
		}
	}
}

func TestGroupUpdateChecksPublicationPermission(t *testing.T) {
	store := newGroupHTTPTestStore()
	store.tenantByID["group-1"] = "one"
	body := `{"name":"group","enabled":false,"bindings":[],"expectedVersion":2,"expectedRouteVersion":7}`
	user := UserPrincipal{TenantID: "one", UserID: "u", Scopes: []string{"notification:manage"}}
	for _, want := range []int{403, 200} {
		request := httptest.NewRequest(http.MethodPut, "/api/v2/notification-groups/group-1", strings.NewReader(body))
		request.Header.Set("Idempotency-Key", "group-save-active")
		response := httptest.NewRecorder()
		serveNotificationGroupRoutes(response, request, user, store)
		if response.Code != want {
			t.Fatalf("status %d want %d: %s", response.Code, want, response.Body.String())
		}
		user.Roles = []string{"TENANT_ADMIN"}
	}
	if store.updateCalls != 1 || store.expectedRoute == nil || *store.expectedRoute != 7 {
		t.Fatal("missing publication precondition")
	}
}

func TestGroupGetIsTenantScopedWithoutLegacyProjections(t *testing.T) {
	store := newGroupHTTPTestStore()
	store.groups["group-1"] = contract.GroupView{
		ID: "group-1", Name: "Native", Bindings: []contract.GroupBinding{}, Version: 1, Revision: 1,
		MigrationState: "native",
	}
	store.tenantByID["group-1"] = "tenant-1"
	request := httptest.NewRequest(http.MethodGet, "/api/v2/notification-groups/group-1", nil)
	response := httptest.NewRecorder()
	serveNotificationGroupRoutes(response, request, UserPrincipal{TenantID: "tenant-1", UserID: "reader", Scopes: []string{"notification:read"}}, store)
	if response.Code != http.StatusOK || store.lastTenant != "tenant-1" || strings.Contains(response.Body.String(), `"sourceProjections"`) || !strings.Contains(response.Body.String(), `"migrationState":"native"`) {
		t.Fatalf("tenant-scoped policy read failed: status=%d tenant=%q body=%s", response.Code, store.lastTenant, response.Body.String())
	}

	response = httptest.NewRecorder()
	request = httptest.NewRequest(http.MethodGet, "/api/v2/notification-groups/group-1", nil)
	serveNotificationGroupRoutes(response, request, UserPrincipal{TenantID: "tenant-2", UserID: "reader", Scopes: []string{"notification:read"}}, store)
	if response.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant group lookup status = %d, want 404", response.Code)
	}
}

func TestNativeGroupUpdateWithoutProjectionDependency(t *testing.T) {
	store := newGroupHTTPTestStore()
	store.groups["group-1"] = contract.GroupView{
		ID: "group-1", Name: "Native", Enabled: false, Bindings: []contract.GroupBinding{}, Version: 1, Revision: 1,
		MigrationState: "native",
	}
	store.tenantByID["group-1"] = "tenant-1"
	body := `{"expectedVersion":1,"name":"Renamed native group","enabled":false,"bindings":[]}`
	request := httptest.NewRequest(http.MethodPut, "/api/v2/notification-groups/group-1", strings.NewReader(body))
	request.Header.Set("Idempotency-Key", "group-update-key-0001")
	response := httptest.NewRecorder()
	serveNotificationGroupRoutes(response, request, UserPrincipal{TenantID: "tenant-1", UserID: "admin", Scopes: []string{"notification:manage"}}, store)
	if response.Code != http.StatusOK || store.updateCalls != 1 || !strings.Contains(response.Body.String(), `"name":"Renamed native group"`) {
		t.Fatalf("native group update failed: status=%d calls=%d body=%s", response.Code, store.updateCalls, response.Body.String())
	}
}

func TestNotificationGroupPageQueryRejectsUnknownDuplicateAndOverflow(t *testing.T) {
	for _, query := range []string{"page=1&page=2", "page=1&tenantId=other", "page=999999999999999999999999&pageSize=10"} {
		if _, _, err := parseNotificationGroupPage(httptest.NewRequest(http.MethodGet, "/?"+query, nil).URL.Query()); err == nil {
			t.Fatalf("invalid group page query accepted: %s", query)
		}
	}
	page, pageSize, err := parseNotificationGroupPage(httptest.NewRequest(http.MethodGet, "/?page=2&pageSize=10", nil).URL.Query())
	if err != nil || page != 2 || pageSize != 10 {
		t.Fatalf("valid group page = %d/%d (%v)", page, pageSize, err)
	}
}
