package nodered

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"

	"strings"
	"sync"
	"time"

	"project/internal/service"
	"project/pkg/endpoint"
	"project/pkg/utils"
)

var instanceLock sync.Mutex

func issue(key []byte, instance, subject string) (string, error) {
	nonce := make([]byte, 24)
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	b, err := json.Marshal(map[string]any{"aud": instance, "sub": subject, "exp": time.Now().Unix() + 45, "jti": hex.EncodeToString(nonce)})
	if err != nil {
		return "", err
	}
	enc := base64.RawURLEncoding
	body := enc.EncodeToString(b)
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(body))
	return body + "." + enc.EncodeToString(mac.Sum(nil)), nil
}

func instanceID(tenant string) string {
	return fmt.Sprintf("tp-nr-%x", sha256.Sum256([]byte(tenant)))[:22]
}

func managed(c *endpoint.Call, user *utils.UserClaims, editor string) {
	fail := func(status int) { c.JSON(status, map[string]any{"code": status, "message": http.StatusText(status)}) }
	ok := func(data any) { c.JSON(200, map[string]any{"code": 200, "message": "success", "data": data}) }

	u, err := url.Parse(editor)
	if err != nil || !validEditor(editor) || u.Path != "" && u.Path != "/" {
		fail(503)
		return
	}
	instance := instanceID(user.TenantID)
	if !instanceLock.TryLock() {
		fail(409)
		return
	}
	defer instanceLock.Unlock()
	current, err := agentOperation(c.Request.Context(), instance, "status")
	if err != nil {
		fail(503)
		return
	}
	state := current.State
	op := ""
	switch c.Request.Method {
	case http.MethodPost:
		if strings.HasSuffix(c.FullPath(), "/session") {
			if state != "enabled" {
				fail(409)
				return
			}
			raw, e := os.ReadFile(os.Getenv("NR_SSO_SECRET_FILE"))
			key := strings.TrimSpace(string(raw))
			if _, err := hex.DecodeString(key); e != nil || err != nil || len(key) != 64 {
				fail(503)
				return
			}
			service.RefreshNodeRedPolicies(c.Request.Context(), user.TenantID, c.GetHeader("x-token"))
			ticket, e := issue([]byte(key), instance, user.ID)
			if e != nil {
				fail(503)
				return
			}
			ok(map[string]any{"editorUrl": strings.TrimRight(editor, "/") + "/tp-login/#ticket=" + ticket})
			return
		}
		switch {
		case strings.HasSuffix(c.FullPath(), "/install"):
			if state == "uninstalled" || state == "failed" {
				op = "install"
			}
		case strings.HasSuffix(c.FullPath(), "/upgrade"):
			if state != "enabled" && state != "disabled" {
				fail(409)
				return
			}
			op = "upgrade"
		case strings.HasSuffix(c.FullPath(), "/uninstall"):
			var req struct {
				KeepData bool `json:"keepData"`
			}
			if c.DecodeJSON(&req) != nil || !req.KeepData {
				fail(400)
				return
			}
			if state != "uninstalled" {
				op = "uninstall"
			}
		default:
			fail(404)
			return
		}
	case http.MethodPut:
		var body struct {
			Enabled *bool `json:"enabled"`
		}
		if c.DecodeJSON(&body) != nil || body.Enabled == nil {
			fail(400)
			return
		}
		if state == "uninstalled" {
			fail(409)
			return
		}
		if *body.Enabled && state != "enabled" {
			op = "enable"
		} else if !*body.Enabled && state != "disabled" {
			op = "disable"
		}
	}
	if op != "" {
		if op == "install" || op == "upgrade" || op == "enable" {
			if err := service.EnsureNodeRedKey(c.Request.Context(), user); err != nil {
				fail(503)
				return
			}
		}
		expected := map[string]string{"install": "enabled", "enable": "enabled", "disable": "disabled", "upgrade": state, "uninstall": "uninstalled"}[op]
		current, err = agentOperation(c.Request.Context(), instance, op)
		if err != nil || current.State != expected {
			fail(503)
			return
		}
	}
	ok(View{Managed: true, CanManage: true, State: current.State, Version: current.Version, CanOpen: current.State == "enabled"})
}
