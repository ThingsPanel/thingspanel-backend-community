package nodered

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"project/pkg/endpoint"
	"project/pkg/utils"
)

func TestManaged(t *testing.T) {
	d := t.TempDir()
	t.Setenv("TP_NODE_RED_TENANT_ID", "a")
	t.Setenv("TP_NODE_RED_EDITOR_URL", "http://127.0.0.1:1881/")
	t.Setenv("TP_NODE_RED_MANAGED", "true")
	t.Setenv("NR_SSO_SECRET_FILE", filepath.Join(d, "secret"))
	key := strings.Repeat("ab", 32)
	if err := os.WriteFile(filepath.Join(d, "secret"), []byte(key), 0600); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", filepath.Join(d, "a"))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TP_NODE_RED_AGENT_SOCKET", listener.Addr().String())
	t.Setenv("TP_NODE_RED_AGENT_TOKEN_FILE", filepath.Join(d, "secret"))
	state := "uninstalled"
	var mu sync.Mutex
	srv := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		var request map[string]string
		if r.Method != "POST" || r.URL.Path != "/v1/applications/node-red" || r.Header.Get("Authorization") != "Bearer "+key || json.NewDecoder(r.Body).Decode(&request) != nil || request["instance_id"] != "tp-nr-ca978112ca1bbdca" || len(request) != 2 {
			w.WriteHeader(403)
			return
		}
		switch request["operation"] {
		case "install", "enable":
			state = "enabled"
		case "disable":
			state = "disabled"
		case "uninstall":
			state = "uninstalled"
		case "status", "upgrade":
		default:
			w.WriteHeader(400)
			return
		}
		json.NewEncoder(w).Encode(instanceStatus{State: state, Version: "0.1.0"})
	})}
	go srv.Serve(listener)
	defer srv.Close()
	claims := utils.UserClaims{ID: "tester", TenantID: "a", Authority: "TENANT_ADMIN"}
	r := endpoint.NewScope()
	r.Use(func(c *endpoint.Call) { c.Set("claims", &claims) })
	r.POST("/session", Entry)
	r.POST("/install", Entry)
	r.POST("/upgrade", Entry)
	r.POST("/uninstall", Entry)
	r.GET("/", Entry)
	r.PUT("/", Entry)
	call := func(method, path, body string, code int) View {
		t.Helper()
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("x-token", "test")
		r.HTTPHandler().ServeHTTP(w, req)
		var v struct{ Data View }
		if w.Code != code || json.Unmarshal(w.Body.Bytes(), &v) != nil {
			t.Fatalf("%s %d", path, w.Code)
		}
		return v.Data
	}
	call("POST", "/session", "", 409)
	claims.TenantID = "b"
	call("POST", "/install", "", 403)
	claims.TenantID = "a"
	claims.Delegated = true
	call("POST", "/install", "", 403)
	claims.Delegated = false
	if v := call("POST", "/install", "", 200); !v.Managed || !v.CanOpen || v.EditorURL != "" {
		t.Fatal(v)
	}
	link := call("POST", "/session", "", 200).EditorURL
	if link == call("POST", "/session", "", 200).EditorURL {
		t.Fatal("ticket reused")
	}
	parts := strings.Split(strings.TrimPrefix(link, "http://127.0.0.1:1881/tp-login/#ticket="), ".")
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte(parts[0]))
	if len(parts) != 2 || parts[1] != base64.RawURLEncoding.EncodeToString(mac.Sum(nil)) {
		t.Fatal("signature")
	}
	raw, _ := base64.RawURLEncoding.DecodeString(parts[0])
	var payload struct {
		Sub, Aud, Jti string
		Exp           int64
	}
	if json.Unmarshal(raw, &payload) != nil || payload.Sub != "tester" || payload.Aud == "" || payload.Jti == "" || payload.Exp <= time.Now().Unix() || payload.Exp > time.Now().Unix()+45 {
		t.Fatal("claims")
	}
	call("PUT", "/", `{"enabled":false}`, 200)
	call("POST", "/session", "", 409)
	if v := call("POST", "/upgrade", "", 200); v.State != "disabled" || v.Version != "0.1.0" {
		t.Fatal(v)
	}
	call("POST", "/uninstall", `{}`, 400)
	if v := call("POST", "/uninstall", `{"keepData":true}`, 200); v.State != "uninstalled" {
		t.Fatal(v)
	}
	call("POST", "/session", "", 409)
	t.Setenv("TP_NODE_RED_AGENT_TOKEN_FILE", filepath.Join(d, "absent"))
	call("GET", "/", "", 503)
}
