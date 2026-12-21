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

type bindingMembers struct{}

func (bindingMembers) ResolveMember(_ context.Context, t, id, field string) ([]contract.Recipient, error) {
	if id == "missing" {
		return nil, errContactMissing
	}
	if t != "t" || field != "email" || id == "offline" {
		return nil, ErrLegacyDirectoryUnavailable
	}
	return []contract.Recipient{{Kind: "email", Address: id + "@example.test"}}, nil
}

func TestBindingPostgres(t *testing.T) {
	s, db := newMigratedTestStore(t)
	ctx := context.Background()
	exec := func(sql string) {
		t.Helper()
		if _, e := db.Exec(sql); e != nil {
			t.Fatal(e)
		}
	}
	instance := createFixtureInstance(t, s, "t")
	exec(`INSERT INTO notification_recipient_groups VALUES ('t','rg',1,'Night','[{"kind":"member","id":"alice"},{"kind":"member","id":"bob"}]');
 INSERT INTO notification_templates(tenant_id,id,name,event_type,channel,title,body) VALUES ('t','tpl','Water','alarm','email','draft','draft');
 INSERT INTO notification_template_versions(tenant_id,id,template_id,name,event_type,channel,title,body,version,revision) VALUES ('t','v1','tpl','Water','alarm','email','{{subject}}','{{text}} / {{alarmId}}',2,1)`)
	principal := UserPrincipal{UserID: "admin", TenantID: "t", Scopes: []string{"notification:manage", "notification:read"}, Roles: []string{"TENANT_ADMIN"}}
	validator := &TargetValidator{Instances: s, Plugins: s}
	planner := &SourceResolver{Groups: s, Policies: s, Members: bindingMembers{}, ValidateTarget: validator.Validate}
	h := &NotificationHTTPHandler{Core: &Core{Planner: planner, Store: s}, Store: s}
	call := func(method, path, body string, v2 bool, status int) string {
		t.Helper()
		r := httptest.NewRequest(method, "/api/v2/notification-groups"+path, strings.NewReader(body))
		w := httptest.NewRecorder()
		if v2 {
			r.Header.Set("X-Notification-Binding-Version", "2")
		}
		r.Header.Set("Idempotency-Key", "test-binding-operation-001")
		if !h.ServeNotificationGroupRoutes(w, r, principal) || w.Code != status {
			t.Fatalf("%s %d %s", path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	a := `{"kind":"recipientGroup","recipientGroupId":"rg"}`
	c := `{"kind":"templateVersion","templateVersionId":"v1"}`
	literal := `{"kind":"literal","recipient":{"kind":"email","address":"alice@example.test"}}`
	inline := `{"kind":"text","title":"Alarm","text":"{{text}}"}`
	binding := func(to, content string) string {
		return `{"bindingId":"b","instanceId":"` + instance + `","recipientSource":` + to + `,"contentBinding":` + content + `}`
	}
	preview := func(b string) string {
		return `{"event":{"sourceType":"alarm","subject":"Alarm","text":"Water","variables":{"alarmId":"x"}},"bindings":[` + b + `]}`
	}
	for _, to := range []string{a, literal} {
		for _, content := range []string{c, inline} {
			out := call("POST", "/preview", preview(binding(to, content)), true, 200)
			want := 1
			if to == a {
				want = 2
			}
			var response contract.Envelope[bindingReport]
			if json.Unmarshal([]byte(out), &response) != nil || response.Data.Status != "ready" || response.Data.TargetCount != want || strings.Contains(out, "alice@") || content == c && response.Data.Text != "Water / x" {
				t.Fatal(out)
			}
		}
	}
	b := binding(a, c)
	for _, table := range []string{"notification_requests", "notification_deliveries", "notification_groups"} {
		var n int
		if e := db.QueryRow("SELECT count(*) FROM " + table).Scan(&n); e != nil || n != 0 {
			t.Fatal(table, n, e)
		}
	}
	body := `{"name":"Policy","enabled":true,"bindings":[` + b + `]}`
	call("POST", "", body, false, 409)
	var created contract.Envelope[contract.GroupView]
	if e := json.Unmarshal([]byte(call("POST", "", body, true, 201)), &created); e != nil {
		t.Fatal(e)
	}
	id := created.Data.ID
	if out := call("GET", "/"+id, "", false, 200); !strings.Contains(out, "binding_upgrade_required") || strings.Contains(out, "recipientGroupId") {
		t.Fatal(out)
	}
	put := `{"expectedVersion":1,"name":"Draft","enabled":true,"bindings":[` + binding(literal, inline) + `]}`
	if out := call("PUT", "/"+id, put, false, 409); !strings.Contains(out, "binding_upgrade_required") {
		t.Fatal(out)
	}
	old, e := s.GetGroup(ctx, "t", id)
	if e != nil || old.Revision != 1 || !strings.Contains(string(old.Bindings[0].ContentBinding), "v1") {
		t.Fatal(old, e)
	}
	s.managedSourceDeployment = "dep"
	publishFixture(t, s, "t", id, 1)
	call("PUT", "/"+id, put, true, 200)
	refs, e := s.recipientPolicyReferences(ctx, "t", "rg", nil)
	if e != nil || refs.(map[string]any)["total"] != 1 {
		t.Fatal(refs, e)
	}
	_, event := sourceResolverFixture()
	event.TenantID = "t"
	event.OccurredAt = time.Now().UTC().Format(time.RFC3339Nano)
	event.NotificationGroupID = id
	event.SourceDeploymentID = "dep"
	event.ExpiresAt = "2099-01-01T00:00:00Z"
	event.Payload.Variables = map[string]json.RawMessage{"alarmId": json.RawMessage(`"x"`)}
	plan, e := planner.PlanSourceEvent(ctx, "t", event)
	if e != nil || len(plan.Deliveries) != 2 || *plan.Deliveries[0].Content.Text != "fixture / x" {
		t.Fatal(plan, e)
	}
	// An automation event uses the direct variable set without rewriting its history.
	automation := event
	automation.Payload.Variables = map[string]json.RawMessage{"sourceType": json.RawMessage(`"automation"`)}
	mismatch, e := planner.PlanSourceEvent(ctx, "t", automation)
	if e != nil || mismatch.BlockedReason != "event_type_mismatch" || len(mismatch.Deliveries) != 0 {
		t.Fatal(mismatch, e)
	}
	exec(`INSERT INTO notification_templates(tenant_id,id,name,event_type,channel,title,body) VALUES ('t','direct','Direct','direct','email','draft','draft');
 INSERT INTO notification_template_versions(tenant_id,id,template_id,name,event_type,channel,title,body,version,revision) VALUES ('t','direct1','direct','Direct','direct','email','{{subject}}','{{text}}',2,1)`)
	var direct contract.GroupCreate
	if e = json.Unmarshal([]byte(strings.Replace(body, `"v1"`, `"direct1"`, 1)), &direct); e != nil {
		t.Fatal(e)
	}
	dg, e := s.CreateGroup(ctx, "t", "direct-group-create-01", strings.Repeat("5", 64), direct)
	if e != nil {
		t.Fatal(e)
	}
	publishFixture(t, s, "t", dg.ID, 1)
	automation.OccurredAt = time.Now().UTC().Format(time.RFC3339Nano)
	automation.NotificationGroupID = dg.ID
	automation.SourceEventID = "automation-event"
	autoAccepted, e := h.Core.ReceiveSourceEvent(ctx, SourcePrincipal{DeploymentID: "dep", TenantIDs: []string{"t"}}, "auto-direct-replay-001", automation)
	if e != nil || len(autoAccepted.DeliveryIDs) != 2 {
		t.Fatal(autoAccepted, e)
	}
	var sourceType string
	if e = db.QueryRow("SELECT source_type FROM notification_requests WHERE tenant_id=$1 AND id=$2", "t", autoAccepted.NotificationID).Scan(&sourceType); e != nil || sourceType != "automation" {
		t.Fatal(sourceType, e)
	}
	receive := func() contract.AcceptedData {
		t.Helper()
		accepted, e := h.Core.ReceiveSourceEvent(ctx, SourcePrincipal{DeploymentID: "dep", TenantIDs: []string{"t"}}, "binding-replay-test-001", event)
		if e != nil || len(accepted.DeliveryIDs) != 2 {
			t.Fatal(accepted, e)
		}
		return accepted
	}
	accepted := receive()
	if _, e = s.GetTemplateVersion(ctx, "other", "v1"); e == nil {
		t.Fatal("foreign template")
	}
	if _, e = s.ResolveRecipientGroup(ctx, "other", "rg", "email", bindingMembers{}); e == nil {
		t.Fatal("foreign group")
	}
	if out := call("POST", "/preview", strings.Replace(preview(b), `"alarmId":"x"`, "", 1), true, 200); !strings.Contains(out, "missing_variable") {
		t.Fatal(out)
	}
	exec(`UPDATE notification_recipient_groups SET version=2,members='[{"kind":"member","id":"alice"},{"kind":"member","id":"missing"}]'`)
	if out := call("POST", "/preview", preview(b), true, 200); !strings.Contains(out, `"memberId":"missing"`) || !strings.Contains(out, `"targetCount":1`) || strings.Contains(out, "alice@") {
		t.Fatal(out)
	}
	replay := receive()
	if accepted.NotificationID != replay.NotificationID || strings.Join(accepted.DeliveryIDs, ",") != strings.Join(replay.DeliveryIDs, ",") {
		t.Fatal("retry replaced existing plan")
	}
	event.SourceEventID = "partial-event"
	partial, err := h.Core.ReceiveSourceEvent(ctx, SourcePrincipal{DeploymentID: "dep", TenantIDs: []string{"t"}}, "binding-partial-event-001", event)
	if err != nil || len(partial.DeliveryIDs) != 1 {
		t.Fatal("valid recipient was suppressed", partial, err)
	}
	detail, err := s.GetNotification(ctx, "t", partial.NotificationID)
	if err != nil || len(detail.RecipientIssues) != 1 || detail.RecipientIssues[0].Member != 2 || detail.RecipientIssues[0].Reason != "member_unavailable" {
		t.Fatal("missing recipient issue lost", detail.RecipientIssues, err)
	}
	exec(`UPDATE notification_recipient_groups SET version=3,members='[{"kind":"member","id":"alice"},{"kind":"member","id":"offline"}]'`)
	call("POST", "/preview", preview(b), true, 503)
	event.SourceEventID = "transient-event"
	if _, err = h.Core.ReceiveSourceEvent(ctx, SourcePrincipal{DeploymentID: "dep", TenantIDs: []string{"t"}}, "binding-transient-001", event); err == nil {
		t.Fatal("transient directory failure accepted a partial event")
	}
	var attempts int
	if err = db.QueryRow("SELECT count(*) FROM notification_requests WHERE source_event_id='transient-event'").Scan(&attempts); err != nil || attempts != 0 {
		t.Fatal("transient failure retained an intake record", attempts, err)
	}
}

func TestBindingLimits(t *testing.T) {
	resolver, event := sourceResolverFixture()
	fixture := resolver.Groups.(resolverFixture)
	base := fixture.group.Bindings[0]
	fixture.group.Bindings = nil
	run := func() SourceAcceptancePlan {
		t.Helper()
		resolver.Groups = fixture
		plan, err := resolver.PlanSourceEvent(context.Background(), event.TenantID, event)
		if err != nil {
			t.Fatal(err)
		}
		return plan
	}
	for i := 0; i < 501; i++ {
		b := base
		b.BindingID = itoa(i)
		b.InstanceID = "i" + itoa(i)
		fixture.group.Bindings = append(fixture.group.Bindings, b)
		if i == 499 && len(run().Deliveries) != 500 {
			t.Fatal("500 deliveries rejected")
		}
	}
	if plan := run(); len(plan.Deliveries) != 0 || plan.BlockedReason != "target_limit_exceeded" {
		t.Fatal("501 must block entire plan")
	}
	fixture.group.Bindings = fixture.group.Bindings[:16]
	for i := range fixture.group.Bindings {
		fixture.group.Bindings[i].ContentBinding = []byte(`{"kind":"text","title":"test","text":"{{text}}"}`)
	}
	event.Payload.Text = "a"
	raw, _ := json.Marshal(run().Deliveries)
	remaining := (1 << 20) - len(raw) + 16
	event.Payload.Text = strings.Repeat("a", remaining/16)
	setExtra := func(n int) {
		fixture.group.Bindings[0].ContentBinding = []byte(`{"kind":"text","title":"test","text":"{{text}}` + strings.Repeat("b", n) + `"}`)
	}
	setExtra(remaining % 16)
	raw, _ = json.Marshal(run().Deliveries)
	if len(raw) != 1<<20 {
		t.Fatalf("expected 1MiB, got %d", len(raw))
	}
	setExtra(remaining%16 + 1)
	if plan := run(); len(plan.Deliveries) != 0 || plan.BlockedReason != "expanded_intent_limit_exceeded" {
		t.Fatalf("oversize plan %s", plan.BlockedReason)
	}
}
