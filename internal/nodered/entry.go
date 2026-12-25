// Package nodered manages visibility of a pre-provisioned editor on a single host.
package nodered

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"project/pkg/endpoint"
	"project/pkg/utils"
)

type View struct {
	Version   string `json:"version,omitempty"`
	Managed   bool   `json:"managed"`
	State     string `json:"state"`
	CanManage bool   `json:"canManage"`
	CanOpen   bool   `json:"canOpen"`
	EditorURL string `json:"editorUrl"`
}

func validEditor(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || strings.ContainsAny(raw, "?#\\") {
		return false
	}
	return u.Scheme == "https" || (u.Scheme == "http" && (u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback()))
}

func Entry(c *endpoint.Call) {
	c.Header("Cache-Control", "no-store")
	v := View{State: "uninstalled"}
	respond := func() { c.JSON(200, map[string]any{"code": 200, "message": "success", "data": v}) }
	fail := func(status int) { c.JSON(status, map[string]any{"code": status, "message": http.StatusText(status)}) }
	raw, _ := c.Get("claims")
	user, _ := raw.(*utils.UserClaims)
	tenant := strings.TrimSpace(os.Getenv("TP_NODE_RED_TENANT_ID"))
	write := c.Request.Method != http.MethodGet
	if user == nil || user.ID == "" || user.Delegated || tenant == "" || user.TenantID != tenant || user.Authority != "TENANT_ADMIN" {
		if write {
			fail(403)
		} else {
			respond()
		}
		return
	}
	v.CanManage = true
	editor := os.Getenv("TP_NODE_RED_EDITOR_URL")
	dir := os.Getenv("TP_NODE_RED_STATE_DIR")
	if os.Getenv("TP_NODE_RED_MANAGED") == "true" {
		if c.GetHeader("x-token") == "" {
			fail(403)
			return
		}
		managed(c, user, editor)
		return
	}
	if c.Request.Method == http.MethodPost {
		fail(404)
		return
	}
	if editor == "" || !validEditor(editor) || !filepath.IsAbs(dir) {
		if write {
			fail(503)
			return
		}
		if editor != "" {
			v.State = "failed"
		}
		respond()
		return
	}
	file := filepath.Join(dir, fmt.Sprintf("node-red-%x.enabled", sha256.Sum256([]byte(tenant+"\x00"+editor))))
	if write {
		var req struct {
			Enabled *bool `json:"enabled"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 1024))
		dec.DisallowUnknownFields()
		if dec.Decode(&req) != nil || req.Enabled == nil || dec.Decode(new(any)) != io.EOF {
			fail(400)
			return
		}
		var err error
		if *req.Enabled {
			// Only existence matters. Exclusive creation makes repeated enables idempotent.
			var f *os.File
			f, err = os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if err == nil {
				err = f.Close()
			} else if os.IsExist(err) {
				err = nil
			}
		} else {
			err = os.Remove(file)
			if os.IsNotExist(err) {
				err = nil
			}
		}
		if err != nil {
			fail(503)
			return
		}
	}
	v.State = "disabled"
	if info, err := os.Lstat(file); err == nil && info.Mode().IsRegular() {
		v.State = "enabled"
		v.CanOpen = true
		v.EditorURL = editor
	} else if parent, e := os.Stat(dir); !os.IsNotExist(err) || e != nil || !parent.IsDir() {
		if write {
			fail(503)
			return
		}
		v.State = "failed"
	}
	respond()
}
