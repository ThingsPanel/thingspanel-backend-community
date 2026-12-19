package notification

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestTemplateCatalogRenderer(t *testing.T) {
	p := templateSample("alarm")
	v := TemplateVersion{TemplateContent: TemplateContent{EventType: "alarm", Channel: "email", Title: "【告警】{{ $.payload.subject }}", Text: "{{text}} / {{variables.alarmId}} · {{alarmKind}}"}}
	title, text, err := v.Render("email", p)
	a, _ := renderNotificationText(v.Title, p)
	b, _ := renderNotificationText(v.Text, p)
	if err != nil || title != a || text != b || !strings.HasSuffix(text, "demo · history") {
		t.Fatal(title, text, err)
	}
	if _, _, err = v.Render("sms", p); err == nil {
		t.Fatal("channel mismatch")
	}
	v.EventType = "direct"
	if _, _, err = v.Render("email", p); err == nil {
		t.Fatal("alarm variables in direct notification")
	}
	v.EventType = "alarm"
	for _, invalid := range []string{"{{level}}", "{{ alarmId | upper }}", "{{text", "{{unknown}}"} {
		v.Text = invalid
		if _, _, err = v.Render("email", p); err == nil {
			t.Fatal(invalid)
		}
	}
}

func templateCall(t *testing.T, h *NotificationHTTPHandler, p UserPrincipal, method, path, body, key string, status int) map[string]any {
	t.Helper()
	r := httptest.NewRequest(method, templateRoot+path, strings.NewReader(body))
	if key != "" {
		r.Header.Set("Idempotency-Key", key)
	}
	w := httptest.NewRecorder()
	if !h.ServeTemplateCatalog(w, r, p) || w.Code != status {
		t.Fatalf("%s %s want %d got %d %s", method, path, status, w.Code, w.Body.String())
	}
	var result struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result.Data
}
func catalogAdmin(tenant string) UserPrincipal {
	return UserPrincipal{TenantID: tenant, UserID: "admin", Roles: []string{"TENANT_ADMIN"}, Scopes: scopesForAuthority("TENANT_ADMIN")}
}
func TestTemplateCatalogPreview(t *testing.T) {
	// An inert database would panic on access. Previews only render.
	h := &NotificationHTTPHandler{Store: &Store{db: &sql.DB{}}}
	p := catalogAdmin("A")
	body := `{"eventType":"alarm","channel":"email","title":"{{subject}}","text":"{{text}} / {{alarmId}}"}`
	res := templateCall(t, h, p, "POST", "/preview", body, "", 200)
	if res["queued"] != float64(0) || res["title"] != "[ALERT] N13-demo" {
		t.Fatal(res)
	}
	templateCall(t, h, p, "POST", "/preview", strings.Replace(body, "alarmId", "level", 1), "", 422)
	templateCall(t, h, p, "POST", "/preview", body[:len(body)-1]+`,"payload":{"subject":"告警","text":"通知","variables":{}}}`, "", 422)
	templateCall(t, h, p, "POST", "/preview", body[:len(body)-1]+`,"title":"x"}`, "", 400)
	templateCall(t, h, p, "POST", "/preview", body[:len(body)-1]+`,"tenantId":"B"}`, "", 400)
	templateCall(t, h, p, "POST", "", body, "", 400)
	p.Roles = []string{"TENANT_USER"}
	templateCall(t, h, p, "GET", "", "", "", 403)
	templateCall(t, h, UserPrincipal{}, "GET", "", "", "", 401)
}
func TestTemplateCatalogPostgres(t *testing.T) {
	db := openNotificationTestDB(t)
	migration, err := os.ReadFile("migrations/0006_template_catalog.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(string(migration)); err != nil {
		t.Fatal(err)
	}
	h := &NotificationHTTPHandler{Store: &Store{db: db}}
	a, b := catalogAdmin("A"), catalogAdmin("B")
	body := `{"name":"水位","eventType":"alarm","channel":"email","title":"{{subject}}","text":"{{text}} / {{alarmId}}"}`
	d := templateCall(t, h, a, "POST", "", body, "create-01", 201)
	path := "/" + d["id"].(string)
	templateCall(t, h, a, "POST", "", body+" ", "create-01", 409)
	templateCall(t, h, b, "GET", path, "", "", 404)
	templateCall(t, h, b, "POST", path+"/archive", `{"expectedVersion":1}`, "archive-1", 404)
	templateCall(t, h, a, "POST", path+"/versions", `{"channel":"sms","expectedVersion":1}`, "badmatch", 422)
	pub := `{"channel":"email","expectedVersion":1}`
	first := templateCall(t, h, a, "POST", path+"/versions", pub, "publish-1", 201)
	v1 := first["templateVersionId"].(string)
	edit := `{"name":"短信","eventType":"direct","channel":"sms","title":"","text":"第二版 {{text}}","expectedVersion":2}`
	// Two editors start from the same optimistic version. Only one may commit.
	results := make(chan int, 2)
	for _, key := range []string{"update-1", "update-2"} {
		go func() {
			req := httptest.NewRequest("PUT", templateRoot+path, strings.NewReader(edit))
			req.Header.Set("Idempotency-Key", key)
			w := httptest.NewRecorder()
			h.ServeTemplateCatalog(w, req, a)
			results <- w.Code
		}()
	}
	if x, y := <-results, <-results; !((x == 200 && y == 409) || (x == 409 && y == 200)) {
		t.Fatalf("concurrent edits: %d, %d", x, y)
	}
	if replay := templateCall(t, h, a, "POST", path+"/versions", pub, "publish-1", 201); replay["templateVersionId"] != v1 {
		t.Fatal(replay)
	}
	second := templateCall(t, h, a, "POST", path+"/versions", `{"channel":"sms","expectedVersion":3}`, "publish-2", 201)
	if second["revision"] != float64(2) {
		t.Fatal(second)
	}
	if rows := templateCall(t, h, a, "GET", path+"/versions", "", "", 200); rows["total"] != float64(2) {
		t.Fatal(rows)
	}
	if rows := templateCall(t, h, a, "GET", "?channel=email", "", "", 200); rows["total"] != float64(0) {
		t.Fatal(rows)
	}
	templateCall(t, h, a, "POST", path+"/archive", `{"expectedVersion":4}`, "archive-1", 200)
	templateCall(t, h, a, "PUT", path, edit, "update-3", 409)
	templateCall(t, h, b, "GET", path+"/versions/"+v1, "", "", 404)
	templateCall(t, h, a, "GET", "/wrong/versions/"+v1, "", "", 404)
	version := templateCall(t, h, a, "GET", path+"/versions/"+v1, "", "", 200)
	if version["text"] != "{{text}} / {{alarmId}}" || version["channel"] != "email" {
		t.Fatal(version)
	}
	if _, err := h.Store.GetTemplateVersion(context.Background(), "B", v1); err == nil {
		t.Fatal("cross tenant")
	}
}
