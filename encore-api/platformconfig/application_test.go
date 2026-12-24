package platformconfig

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"encore.app/l1-access/authn"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestNodeRedApplicationPrivacy(t *testing.T) {
	for _, d := range []*authn.Data{nil, {UserID: "u", TenantID: "b", Roles: []string{"TENANT_ADMIN"}}, {UserID: "u", TenantID: "a", Roles: []string{"TENANT_ADMIN"}, Delegated: true}, {UserID: "u", TenantID: "a", Roles: []string{"SYS_ADMIN"}}, {UserID: "u", TenantID: "a", Roles: []string{"TENANT_USER"}}} {
		v, e := readNodeRedApplication(context.Background(), d, func(context.Context, string, string) (bool, error) {
			t.Fatal("unauthorized database access")
			return true, nil
		}, func(k string) string {
			if k == "TP_NODE_RED_TENANT_ID" {
				return "a"
			}
			return "private"
		})
		if e != nil || v != (nodeRedApplication{State: "uninstalled"}) {
			t.Fatal(v, e)
		}
	}
}
func TestNodeRedApplicationAgentStatus(t *testing.T) {
	t.Setenv("TMPDIR", "/tmp")
	dir := t.TempDir()
	socket := filepath.Join(dir, "agent.sock")
	token := filepath.Join(dir, "token")
	if e := os.WriteFile(token, []byte("isolated-token"), 0600); e != nil {
		t.Fatal(e)
	}
	l, e := net.Listen("unix", socket)
	if e != nil {
		t.Fatal(e)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		if r.Method != "POST" || r.URL.Path != "/v1/applications/node-red" || r.Header.Get("Authorization") != "Bearer isolated-token" || json.NewDecoder(r.Body).Decode(&body) != nil || len(body) != 2 || body["operation"] != "status" || body["instance_id"] != "tp-nr-ca978112ca1bbdca" {
			t.Error("unexpected host operation")
			http.Error(w, "bad", 400)
			return
		}
		_, _ = w.Write([]byte(`{"state":"enabled","version":"0.1.4"}`))
	})}
	go srv.Serve(l)
	defer srv.Close()
	env := map[string]string{"TP_NODE_RED_TENANT_ID": "a", "TP_NODE_RED_MANAGED": "true", "TP_NODE_RED_EDITOR_URL": "https://editor.invalid", "TP_NODE_RED_AGENT_SOCKET": socket, "TP_NODE_RED_AGENT_TOKEN_FILE": token}
	get := func(k string) string { return env[k] }
	d := &authn.Data{UserID: "u", TenantID: "a", Roles: []string{"tenant_admin", "TENANT_ADMIN"}}
	current := func(context.Context, string, string) (bool, error) { return true, nil }
	v, e := readNodeRedApplication(context.Background(), d, current, get)
	if e != nil || !v.Managed || !v.CanOpen || v.Version != "0.1.4" || v.EditorURL != "" {
		t.Fatal(v, e)
	}
	srv.Close()
	if _, e := readNodeRedApplication(context.Background(), d, current, get); e == nil {
		t.Fatal("unavailable Agent advertised ready")
	}
	v, e = readNodeRedApplication(context.Background(), d, func(context.Context, string, string) (bool, error) { return false, nil }, get)
	if e != nil || v.CanManage || v.CanOpen || v.Version != "" {
		t.Fatal("disabled account leaked status", v, e)
	}
}

func TestNodeRedApplicationUnmanagedMarkerAndUnavailableDatabase(t *testing.T) {
	dir := t.TempDir()
	editor := "http://127.0.0.1:1880"
	env := map[string]string{"TP_NODE_RED_TENANT_ID": "a", "TP_NODE_RED_EDITOR_URL": editor, "TP_NODE_RED_STATE_DIR": dir}
	get := func(k string) string { return env[k] }
	data := &authn.Data{UserID: "u", TenantID: "a", Roles: []string{"TENANT_ADMIN"}}
	current := func(context.Context, string, string) (bool, error) { return true, nil }
	v, e := readNodeRedApplication(context.Background(), data, current, get)
	if e != nil || v.State != "disabled" || v.CanOpen || v.EditorURL != "" {
		t.Fatal(v, e)
	}
	file := filepath.Join(dir, fmt.Sprintf("node-red-%x.enabled", sha256.Sum256([]byte("a\x00"+editor))))
	if e := os.WriteFile(file, nil, 0600); e != nil {
		t.Fatal(e)
	}
	v, e = readNodeRedApplication(context.Background(), data, current, get)
	if e != nil || v.State != "enabled" || !v.CanOpen || v.EditorURL != editor {
		t.Fatal(v, e)
	}
	env["TP_NODE_RED_EDITOR_URL"] = "https://user:secret@editor.invalid"
	v, e = readNodeRedApplication(context.Background(), data, current, get)
	if e != nil || v.State != "failed" || v.CanOpen || v.EditorURL != "" {
		t.Fatal(v, e)
	}
	if _, e := readNodeRedApplication(context.Background(), data, func(context.Context, string, string) (bool, error) { return false, errors.New("db offline") }, get); e == nil {
		t.Fatal("database failure ignored")
	}
}
