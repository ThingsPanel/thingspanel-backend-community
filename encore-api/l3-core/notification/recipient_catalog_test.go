package notification

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"

	"encore.app/l3-core/notification/contract"
)

func TestRecipientCatalogValidation(t *testing.T) {
	for _, v := range []string{"invalid", "a@", "user@example.test\nX: evil", "A <a@example.test>"} {
		if validCatalogAddress("email", v) {
			t.Fatal(v)
		}
	}
	for _, v := range []string{"111", "phone", " 12345678"} {
		if validCatalogAddress("phone", v) {
			t.Fatal(v)
		}
	}
	var h NotificationHTTPHandler
	for _, role := range []string{"TENANT_USER", "SYS_ADMIN"} {
		for _, method := range []string{"GET", "POST"} {
			w := httptest.NewRecorder()
			h.ServeRecipientCatalog(w, httptest.NewRequest(method, catalogRoot+"recipient-groups", nil), UserPrincipal{UserID: "u", TenantID: "t", Roles: []string{role}, Scopes: scopesForAuthority(role)})
			if w.Code != 403 {
				t.Fatal(role, method, w.Code)
			}
		}
	}
}

type catalogTestResolver struct{}

func (catalogTestResolver) ResolveMember(_ context.Context, tenant, id, field string) ([]contract.Recipient, error) {
	if tenant != "t" || id != "m1" || field != "email" {
		return nil, ErrLegacyDirectoryUnavailable
	}
	return []contract.Recipient{{Kind: "email", Address: "member@example.test"}}, nil
}

func TestRecipientCatalogPostgres(t *testing.T) {
	db := openNotificationTestDB(t)
	migration, err := os.ReadFile("migrations/0005_recipient_catalog.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(string(migration)); err != nil {
		t.Fatal(err)
	}
	protector, err := NewAESGCMProtector("test", map[string][]byte{"test": bytes.Repeat([]byte{3}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	store, err := NewStore(StoreOptions{DB: db, Protector: protector})
	if err != nil {
		t.Fatal(err)
	}
	directory := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/user" || r.Header.Get("x-token") != "test-token" {
			t.Error("directory authorization")
			w.WriteHeader(403)
			return
		}
		fmt.Fprint(w, `{"code":200,"data":{"total":1,"list":[{"tenant_id":"t","id":"m1","name":"值班员","email":"member@example.test","status":"N"}]}}`)
	}))
	defer directory.Close()
	h := NotificationHTTPHandler{Store: store, Verifier: &ManagementService{tenantDirectory: &LegacyDirectoryReader{base: directory.URL, client: directory.Client()}}}
	p := UserPrincipal{UserID: "admin", TenantID: "t", Roles: []string{"TENANT_ADMIN"}, Scopes: scopesForAuthority("TENANT_ADMIN")}
	call := func(method, path, body, key string, status int) map[string]any {
		t.Helper()
		r := httptest.NewRequest(method, catalogRoot+path, strings.NewReader(body))
		r.Header.Set("Idempotency-Key", "catalog-key-"+key)
		r.Header.Set("Authorization", "Bearer test-token")
		w := httptest.NewRecorder()
		if !h.ServeRecipientCatalog(w, r, p) || w.Code != status || strings.Contains(w.Body.String(), "@example.test") {
			t.Fatalf("%s %s %d %s", method, path, w.Code, w.Body.String())
		}
		var result struct {
			Data      map[string]any
			Details   struct{ Reason string }
			RequestID string
		}
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || result.RequestID == "" || status >= 400 && result.Details.Reason == "" {
			t.Fatal(w.Body.String())
		}
		return result.Data
	}
	const contact = `{"name":"外部值班","enabled":true,"email":"night@example.test"}`
	a := call("POST", "contacts", contact, "a", 201)
	if !reflect.DeepEqual(a, call("POST", "contacts", contact, "a", 201)) {
		t.Fatal("replay")
	}
	call("POST", "contacts", contact+" ", "a", 409)
	call("POST", "contacts", `{"name":"非法","enabled":true,"email":"bad"}`, "bad", 400)
	call("POST", "contacts", `{"name":"非法","enabled":true,"phone":"a"}`, "phone", 400)
	call("POST", "contacts", `{"name":"非法","tenantId":"other","enabled":true}`, "tenant", 400)
	call("POST", "contacts", `{"name":"非法","name":"B","enabled":true}`, "dupe", 400)
	if call("GET", "recipients?q=值班", "", "", 200)["total"] != float64(2) {
		t.Fatal("search")
	}
	id := a["id"].(string)
	call("PUT", "contacts/m1", `{"expectedVersion":1,"name":"非法","enabled":false}`, "member", 404)
	call("POST", "recipient-groups", `{"name":"空","members":[]}`, "empty", 400)
	call("POST", "recipient-groups", `{"name":"递归","members":[{"kind":"group","id":"g"}]}`, "nested", 400)
	call("POST", "recipient-groups", `{"name":"跨租户","members":[{"kind":"member","id":"missing"}]}`, "foreign", 404)
	ref := `{"kind":"contact","id":"` + id + `"}`
	body := `{"name":"夜班","members":[` + ref + `,` + ref + `,{"kind":"member","id":"m1"}]}`
	g := call("POST", "recipient-groups", body, "group", 201)
	gid := g["id"].(string)
	path := "recipient-groups/" + gid
	if g["reachable"].(map[string]any)["email"] != float64(2) || len(g["members"].([]any)) != 2 || len(g["missing"].([]any)) != 2 {
		t.Fatal(g)
	}
	if _, err = db.Exec("CREATE TEMP TABLE notification_groups(tenant_id text,id text,current_revision bigint,updated_at timestamptz)"); err != nil {
		t.Fatal(err)
	}
	call("GET", path+"/references", "", "", 200)
	call("GET", path+"/references?page=0", "", "", 400)
	before, err := store.ResolveRecipientGroup(context.Background(), "t", gid, "email", catalogTestResolver{})
	if err != nil || len(before.Targets) != 2 || before.Version != 1 {
		t.Fatal(before, err)
	}
	p.TenantID = "other"
	call("GET", path, "", "", 404)
	call("PUT", "contacts/"+id, `{"expectedVersion":1,"enabled":false,"name":"A"}`, "x", 404)
	call("POST", "recipient-groups", `{"name":"非法","members":[`+ref+`]}`, "cross", 404)
	if _, err = store.ResolveRecipientGroup(context.Background(), "other", gid, "email", catalogTestResolver{}); err == nil {
		t.Fatal("cross tenant")
	}
	p.TenantID = "t"
	edit := `{"expectedVersion":1,"name":"换班","members":[` + ref + `]}`
	call("PUT", path, edit, "edit", 200)
	call("PUT", path, edit, "stale", 409)
	after, err := store.ResolveRecipientGroup(context.Background(), "t", gid, "email", nil)
	if err != nil || after.Version != 2 || len(after.Targets) != 1 || after.Targets[0].Address != "night@example.test" {
		t.Fatal(after, err)
	}
	call("PUT", "contacts/"+id, `{"name":"外部值班","enabled":false,"expectedVersion":1}`, "disable", 200)
	if !reflect.DeepEqual(a, call("POST", "contacts", contact, "a", 201)) {
		t.Fatal("stale replay")
	}
	blocked, err := store.ResolveRecipientGroup(context.Background(), "t", gid, "email", nil)
	if err != nil || len(blocked.Targets) != 0 || len(blocked.Missing) != 1 || blocked.Missing[0].Reason != "disabled" {
		t.Fatal(blocked, err)
	}
	var n int
	if err = db.QueryRow("SELECT count(*) FROM notification_recipient_audit WHERE tenant_id='t' AND actor_id='admin'").Scan(&n); err != nil || n != 4 {
		t.Fatal(n, err)
	}
}

func TestRecipientCatalogDistinctTargets(t *testing.T) {
	a, b := RecipientCatalogRef{"member", "1"}, RecipientCatalogRef{"contact", "2"}
	g := RecipientCatalogGroup{Members: []RecipientCatalogRef{a, b}}
	people := catalogPeople{
		a: {Name: "甲", Enabled: true, Email: "a@example.test", Phone: "13800000000"},
		b: {Name: "乙", Enabled: true, Email: "A@example.test"},
	}
	g.preview(people)
	if g.Reachable["email"] != 1 || g.Reachable["sms"] != 1 || len(g.Missing) != 1 || g.Missing[0].ID != b.ID || g.Missing[0].Channel != "sms" {
		t.Fatal(g)
	}
}
