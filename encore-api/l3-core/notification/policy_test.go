package notification

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"encore.app/l3-core/notification/contract"
)

func TestPolicyManagementRequiresTenantAdminAndCAS(t *testing.T) {
	h := new(NotificationHTTPHandler)
	p := UserPrincipal{TenantID: "one", UserID: "admin", Roles: []string{"TENANT_ADMIN"}, Scopes: []string{"notification:manage", "notification:read"}}
	for _, tc := range []struct {
		path, method, body string
		code               int
	}{
		{policyPublicationPath, "POST", `{"nativeGroupId":"g","operation":"publish","groupRevision":2,"expectedRouteVersion":0}`, 503},
		{policyPublicationPath, "POST", `{"nativeGroupId":"g","operation":"publish","expectedRouteVersion":0}`, 400},
		{policyPublicationPath, "POST", `{"nativeGroupId":"g","operation":"unpublish","groupRevision":2,"expectedRouteVersion":1}`, 400},
		{policyPublicationPath, "POST", `{"nativeGroupId":"g","operation":"unpublish","expectedRouteVersion":1}`, 503},
		{defaultPolicyPath, "PUT", `{"nativeGroupId":"","expectedVersion":1}`, 503},
		{defaultPolicyPath, "PUT", `{"nativeGroupId":"g","tenantId":"other","expectedVersion":0}`, 400},
		{defaultPolicyPath, "PUT", `{"nativeGroupId":"g"}`, 400},
		{defaultPolicyPath, "PUT", `{"nativeGroupId":"","nativeGroupId":"g","expectedVersion":0}`, 400},
		{defaultPolicyPath + "?tenantId=other", "GET", "", 400},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Idempotency-Key", "policy-change-key")
		_, err := h.policyRequest(req, p)
		if status, _ := notificationErrorStatus(err); status != tc.code {
			t.Errorf("%s %s got %v", tc.path, tc.body, err)
		}
	}
	for _, bad := range []UserPrincipal{{UserID: "x", TenantID: "one", Roles: []string{"TENANT_USER"}, Scopes: p.Scopes}, {UserID: "x", Roles: []string{"SYS_ADMIN"}, Scopes: p.Scopes}, {UserID: "x", TenantID: "one", Roles: p.Roles, Scopes: []string{"notification:read"}}} {
		_, err := h.policyRequest(httptest.NewRequest("PUT", defaultPolicyPath, nil), bad)
		if status, _ := notificationErrorStatus(err); status != 403 {
			t.Fatal(err)
		}
	}
}

func TestPolicySelectionAtEvent(t *testing.T) {
	for _, tc := range []struct {
		name, id, purpose             string
		useDefault, published, direct bool
		reason                        string
	}{
		{"explicit", "group", "", false, true, false, ""},
		{"default", "group", "alarm", true, true, false, ""},
		{"none", "", "", true, false, false, "no_default"},
		{"stopped", "group", "", true, false, false, "group_revision_unavailable"},
		{"no fallback", "different", "", false, true, false, "policy_unavailable"},
		{"wrong purpose", "group", "direct", false, true, false, "event_type_mismatch"},
		{"direct cannot default", "group", "", true, true, true, "event_type_mismatch"},
		{"direct", "group", "direct", false, true, true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, e := sourceResolverFixture()
			e.GroupRevision = 0
			e.UseDefault = tc.useDefault
			if e.UseDefault {
				e.NotificationGroupID = ""
			}
			if tc.direct {
				e.Payload.Variables["sourceType"] = json.RawMessage(`"automation"`)
			}
			f := r.Groups.(resolverFixture)
			f.publication = policyPublication{ID: tc.id, Revision: 7, Published: tc.published, EventType: tc.purpose}
			f.group.Revision = 7
			r.Policies = f
			r.Groups = f
			core := Core{Store: &coreStoreSpy{}, Planner: r}
			_, err := core.ReceiveSourceEvent(context.Background(), SourcePrincipal{DeploymentID: e.SourceDeploymentID, TenantIDs: []string{e.TenantID}}, "event-key-01", e)
			plan := core.Store.(*coreStoreSpy).plan
			if err != nil || plan.BlockedReason != tc.reason {
				t.Fatalf("reason=%s error=%v", plan.BlockedReason, err)
			}
			if tc.reason != "" && len(plan.Deliveries) != 0 {
				t.Fatal("blocked event had deliveries")
			}
			if tc.reason == "" && (len(plan.Deliveries) != 1 || plan.Event.GroupRevision != 7 || plan.Event.NotificationGroupID != "group") {
				t.Fatal("wrong published revision")
			}
		})
	}
}

func publishFixture(t *testing.T, s *Store, tenant, id string, rev int64) {
	t.Helper()
	_, err := s.changePolicy(context.Background(), tenant, "publish-"+id, strings.Repeat("a", 64), publicationChange{ID: id, Operation: "publish", Revision: rev}, nil)
	if err != nil {
		t.Fatal(err)
	}
}

func TestPublicPolicySavePostgres(t *testing.T) {
	s, db := newMigratedTestStore(t)
	ctx := context.Background()
	const tenant = "tenant-policy-save"
	r, _ := sourceResolverFixture()
	b := r.Groups.(resolverFixture).group.Bindings[0]
	b.InstanceID = createFixtureInstance(t, s, tenant)
	route := int64(0)
	body := contract.GroupCreate{Name: "shared", Enabled: true, Bindings: []contract.GroupBinding{b}, ExpectedRouteVersion: &route}
	digest := strings.Repeat("b", 64)
	g, err := s.CreateGroup(ctx, tenant, "create-active-policy", digest, body)
	if err != nil {
		t.Fatal(err)
	}
	check := func(version, publication int64, active bool) {
		t.Helper()
		got, e := s.GetGroup(ctx, tenant, g.ID)
		if e != nil || got.Version != version {
			t.Fatal(got.Version, e)
		}
		_, p, e := readPolicies(ctx, db, tenant, g.ID, 0)
		if e != nil || p.Version != publication || p.Ready != active || p.Published != active || (active && p.EffectiveRevision != version) {
			t.Fatal(p, e)
		}
	}
	check(1, 1, true)
	edit := func(key string, version int64) error {
		_, e := s.UpdateGroup(ctx, tenant, g.ID, key, digest, contract.GroupUpdate{ExpectedVersion: version, GroupCreate: body})
		return e
	}
	if e := edit("stale-activation", 1); !isStoreError(e, StoreErrorVersionConflict) {
		t.Fatal(e)
	}
	check(1, 1, true)
	route = 1
	body.Name = "updated"
	for i := 0; i < 2; i++ {
		if e := edit("save-and-activate", 1); e != nil {
			t.Fatal(e)
		}
	}
	check(2, 2, true)
	if _, err = s.changePolicy(ctx, tenant, "disable-shared", digest, publicationChange{ID: g.ID, Operation: "unpublish", Expected: 2}, nil); err != nil {
		t.Fatal(err)
	}
	route = 2
	if e := edit("stale-after-stop", 2); !isStoreError(e, StoreErrorVersionConflict) {
		t.Fatal(e)
	}
	check(2, 3, false)
	route = 3
	body.Enabled = false
	if e := edit("save-stopped", 2); e != nil {
		t.Fatal(e)
	}
	check(3, 3, false)
	body.Enabled = true
	if e := edit("restart-stopped", 3); e != nil {
		t.Fatal(e)
	}
	check(4, 4, true)
	route = 4
	body.Enabled = false
	if e := edit("accidental-stop", 4); !isStoreError(e, StoreErrorVersionConflict) {
		t.Fatal(e)
	}
	check(4, 4, true)
}

func TestPolicyPublicationPostgres(t *testing.T) {
	s, db := newMigratedTestStore(t)
	s.managedSourceDeployment = "dep"
	ctx := context.Background()
	tenant := "tenant-publications"
	r, _ := sourceResolverFixture()
	b := r.Groups.(resolverFixture).group.Bindings[0]
	b.InstanceID = createFixtureInstance(t, s, tenant)
	create := contract.GroupCreate{Name: "alerts", Enabled: true, Bindings: []contract.GroupBinding{b}}
	group, err := s.CreateGroup(ctx, tenant, "policy-group-create", strings.Repeat("1", 64), create)
	if err != nil {
		t.Fatal(err)
	}
	id := group.ID
	at := func() time.Time {
		var now time.Time
		if err := db.QueryRow("SELECT clock_timestamp()").Scan(&now); err != nil {
			t.Fatal(err)
		}
		return now
	}
	check := func(tenant, id string, when time.Time, rev int64, active bool) {
		t.Helper()
		p, e := s.PolicyAt(ctx, tenant, "dep", id, when)
		if e != nil || p.Published != active || p.Revision != rev {
			t.Fatal(p, e)
		}
	}
	check(tenant, id, at(), 0, false)
	publishFixture(t, s, tenant, id, 1)
	digest := strings.Repeat("b", 64)
	if _, err = s.changePolicy(ctx, tenant, "choose-default", digest, publicationChange{}, &defaultChange{ID: id}); err != nil {
		t.Fatal(err)
	}
	first := at()
	check(tenant, "", first, 1, true)
	check("other", id, first, 0, false)
	if _, err = s.PolicyAt(ctx, tenant, "other", id, first); err == nil {
		t.Fatal("wrong deployment")
	}
	if _, err = s.UpdateGroup(ctx, tenant, id, "edit-version", digest, contract.GroupUpdate{ExpectedVersion: 1, GroupCreate: create}); err != nil {
		t.Fatal(err)
	}
	check(tenant, id, at(), 1, true)
	change := publicationChange{ID: id, Operation: "publish", Revision: 2, Expected: 1}
	if _, err = s.changePolicy(ctx, tenant, "publish-edit", digest, change, nil); err != nil {
		t.Fatal(err)
	}
	second := at()
	check(tenant, "", second, 2, true)
	if _, err = s.changePolicy(ctx, tenant, "stale-edit", digest, change, nil); !isStoreError(err, StoreErrorVersionConflict) {
		t.Fatal(err)
	}
	if _, err = s.changePolicy(ctx, tenant, "disable-policy", digest, publicationChange{ID: id, Operation: "unpublish", Expected: 2}, nil); err != nil {
		t.Fatal(err)
	}
	check(tenant, id, at(), 2, false)
	check(tenant, "", first, 1, true)
	check(tenant, "", second, 2, true)
	if _, err = s.changePolicy(ctx, tenant, "publish-edit", digest, change, nil); err != nil {
		t.Fatal(err)
	}
	d, _, err := readPolicies(ctx, db, tenant, "", 0)
	if err != nil || d.Selected == nil || d.Selected.Ready || len(d.Available) != 0 {
		t.Fatal(d, err)
	}
	if _, err = s.changePolicy(ctx, tenant, "clear-default", digest, publicationChange{}, &defaultChange{Expected: 1}); err != nil {
		t.Fatal(err)
	}
	check(tenant, "", at(), 0, false)
	check(tenant, "", first, 1, true)
}
