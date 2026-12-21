package notification

import (
	"context"
	"encoding/json"
	"encore.app/l3-core/notification/contract"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestRulePolicyPermissions(t *testing.T) {
	h := new(NotificationHTTPHandler)
	p := UserPrincipal{TenantID: "t", UserID: "admin", Roles: []string{"TENANT_ADMIN"}, Scopes: []string{"notification:manage"}}
	run := func(path string, want int) {
		r := httptest.NewRequest("POST", path, strings.NewReader("{}"))
		r.Header.Set("Idempotency-Key", "confirm-request")
		w := httptest.NewRecorder()
		if !h.ServeNotificationGroupRoutes(w, r, p) || w.Code != want {
			t.Fatal(w.Code)
		}
	}
	run(testBindingsPath, 403)
	run(activatePath, 503)
	p.Roles = []string{"TENANT_USER"}
	run(activatePath, 403)
}

func TestRulePolicyPostgres(t *testing.T) {
	s, db := newMigratedTestStore(t)
	ctx := context.Background()
	p := UserPrincipal{TenantID: "tenant-actions", UserID: "admin", Roles: []string{"TENANT_ADMIN"}, Scopes: []string{"notification:manage", "notification:send_test"}}
	instance := createFixtureInstance(t, s, p.TenantID)
	resolver, _ := sourceResolverFixture()
	resolver.Groups = s
	h := &NotificationHTTPHandler{Store: s, Core: &Core{Store: s, Planner: resolver, ValidateTarget: resolver.ValidateTarget}}
	preview := `{"event":{"sourceType":"alarm","subject":"notice","text":"temperature","variables":{}},"bindings":[{"bindingId":"target-1","instanceId":"` + instance + `","recipientSource":{"kind":"literal","recipient":{"kind":"email","address":"a@example.test"}},"contentBinding":{"kind":"text","title":"{{subject}}","text":"{{text}}"}}]}`
	run := func(path, key, body string, want int) string {
		t.Helper()
		r := httptest.NewRequest("POST", path, strings.NewReader(body))
		r.Header.Set("Idempotency-Key", key)
		w := httptest.NewRecorder()
		if !h.ServeNotificationGroupRoutes(w, r, p) || w.Code != want {
			t.Fatalf("%s %d %s", path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	activate := func(key, body string) string {
		t.Helper()
		var result contract.Envelope[contract.GroupView]
		if json.Unmarshal([]byte(run(activatePath, key, body, 200)), &result) != nil || result.Data.ID == "" {
			t.Fatal("missing snapshot")
		}
		return result.Data.ID
	}
	body := `{"name":"rule","shared":false,"preview":` + preview + `}`
	run("/api/v2/notification-groups/preview", "preview-only", preview, 200)
	id := activate("first-key", body)
	if !strings.HasPrefix(id, rulePolicyPrefix) || activate("retry-key", body) != id {
		t.Fatal("duplicate snapshot")
	}
	run(activatePath, "first-key", strings.Replace(body, "false", "true", 1), 409)
	if _, err := s.GetGroup(ctx, "other", id); err == nil {
		t.Fatal("cross-tenant read")
	}
	if _, err := s.UpdateGroup(ctx, p.TenantID, id, "edit-key", SnapshotDigest(nil), contract.GroupUpdate{}); err == nil {
		t.Fatal("mutable snapshot")
	}
	if _, err := s.changePolicy(ctx, p.TenantID, "set-default", SnapshotDigest(nil), publicationChange{}, &defaultChange{ID: id}); err == nil {
		t.Fatal("private default")
	}
	_, status, err := readPolicies(ctx, db, p.TenantID, id, 0)
	if err != nil || !status.Ready || status.EventType != "alarm" {
		t.Fatal(status, err)
	}
	shared := activate("public-key", strings.Replace(body, "false", "true", 1))
	d, _, err := readPolicies(ctx, db, p.TenantID, "", 0)
	if err != nil || len(d.Available) != 1 || d.Available[0].ID != shared {
		t.Fatal(d, err)
	}
	groups, err := s.ListGroups(ctx, p.TenantID)
	if err != nil || len(groups) != 1 || groups[0].ID != shared {
		t.Fatal(groups, err)
	}
	run(activatePath, "invalid-key", strings.Replace(body, "a@example.test", "invalid", 1), 422)
	var count int
	if err := db.QueryRow("SELECT count(*) FROM notification_requests").Scan(&count); err != nil || count != 0 {
		t.Fatal("unexpected send", err)
	}
	test := `{"targets":["a***@example.test"],"groupVersions":{},"expiresAt":"` + time.Now().Add(5*time.Minute).UTC().Format(time.RFC3339) + `","preview":` + preview + `}`
	run(testBindingsPath, "different-target", strings.Replace(test, "a***", "x***", 1), 409)
	for range 2 {
		run(testBindingsPath, "explicit-test", test, 202)
	}
	if err := db.QueryRow("SELECT count(*) FROM notification_requests").Scan(&count); err != nil || count != 1 {
		t.Fatal("test replay", err, count)
	}
}
