package platformconfig

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"encore.app/l1-access/authn"
)

type nodeRedApplication struct {
	Version   string `json:"version,omitempty"`
	Managed   bool   `json:"managed"`
	State     string `json:"state"`
	CanManage bool   `json:"canManage"`
	CanOpen   bool   `json:"canOpen"`
	EditorURL string `json:"editorUrl"`
}

//encore:api auth raw sensitive method=GET path=/api/v1/applications/node-red
func (s *Service) NodeRedApplication(w http.ResponseWriter, r *http.Request) {
	data, ok := s.pageIdentity(w, r, "api/v1/applications/node-red")
	if !ok {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if os.Getenv("TP_NODE_RED_MANAGED") == "true" && !data.Delegated && data.Roles[0] == "TENANT_ADMIN" &&
		data.TenantID == strings.TrimSpace(os.Getenv("TP_NODE_RED_TENANT_ID")) && r.Header.Get("X-Token") == "" {
		writePlatformJSON(w, http.StatusForbidden, map[string]any{"code": 403, "message": "Forbidden"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	current := func(ctx context.Context, id, tenant string) (bool, error) {
		if s == nil || s.database == nil {
			return false, errors.New("account database unavailable")
		}
		var exists bool
		err := s.database.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE id=$1 AND tenant_id=$2 AND authority='TENANT_ADMIN' AND status='N')`, id, tenant).Scan(&exists)
		return exists, err
	}
	view, err := readNodeRedApplication(ctx, data, current, os.Getenv)
	if err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 503, "message": "application status unavailable"})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "message": "success", "data": view})
}

func readNodeRedApplication(ctx context.Context, data *authn.Data, current func(context.Context, string, string) (bool, error), getenv func(string) string) (nodeRedApplication, error) {
	v := nodeRedApplication{State: "uninstalled"}
	tenant := strings.TrimSpace(getenv("TP_NODE_RED_TENANT_ID"))
	tenantAdmin := false
	if data != nil {
		for _, role := range data.Roles {
			if role == "TENANT_ADMIN" {
				tenantAdmin = true
			}
		}
	}
	if data == nil || data.UserID == "" || data.Delegated || tenant == "" || data.TenantID != tenant || !tenantAdmin {
		return v, nil
	}
	active, err := current(ctx, data.UserID, tenant)
	if err != nil {
		return v, err
	}
	if !active {
		return v, nil
	}
	v.CanManage = true
	editor, dir := getenv("TP_NODE_RED_EDITOR_URL"), getenv("TP_NODE_RED_STATE_DIR")
	u, e := url.Parse(editor)
	valid := e == nil && u.Hostname() != "" && u.User == nil && !strings.ContainsAny(editor, "?#\\") && (u.Scheme == "https" || (u.Scheme == "http" && (u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback())))
	if getenv("TP_NODE_RED_MANAGED") == "true" {
		if !valid || (u.Path != "" && u.Path != "/") {
			return v, errors.New("invalid managed editor")
		}
		status, err := nodeRedAgentStatus(ctx, tenant, getenv)
		if err != nil {
			return v, err
		}
		v.Managed = true
		v.State = status.State
		v.Version = status.Version
		v.CanOpen = status.State == "enabled"
		return v, nil
	}
	if editor == "" || !valid || !filepath.IsAbs(dir) {
		if editor != "" {
			v.State = "failed"
		}
		return v, nil
	}
	file := filepath.Join(dir, fmt.Sprintf("node-red-%x.enabled", sha256.Sum256([]byte(tenant+"\x00"+editor))))
	v.State = "disabled"
	if info, err := os.Lstat(file); err == nil && info.Mode().IsRegular() {
		v.State = "enabled"
		v.CanOpen = true
		v.EditorURL = editor
	} else if parent, e := os.Stat(dir); !os.IsNotExist(err) || e != nil || !parent.IsDir() {
		v.State = "failed"
	}
	return v, nil
}

type nodeRedStatus struct {
	State   string `json:"state"`
	Version string `json:"version"`
}

// Only fixed Agent status is allowed. No Gin request, operation, tenant or URL
// from the browser is forwarded to the host management socket.
func nodeRedAgentStatus(ctx context.Context, tenant string, getenv func(string) string) (nodeRedStatus, error) {
	return nodeRedAgentOperation(ctx, tenant, "status", getenv)
}
func nodeRedAgentOperation(ctx context.Context, tenant, operation string, getenv func(string) string) (nodeRedStatus, error) {
	timeout := 5 * time.Second
	if operation != "status" {
		timeout = 150 * time.Second
	}
	var status nodeRedStatus
	socket, file := getenv("TP_AGENT_SOCKET"), getenv("TP_AGENT_TOKEN_FILE")
	if dedicated := getenv("TP_NODE_RED_AGENT_SOCKET"); dedicated != "" {
		socket, file = dedicated, getenv("TP_NODE_RED_AGENT_TOKEN_FILE")
	}
	if !filepath.IsAbs(socket) || !filepath.IsAbs(file) {
		return status, errors.New("agent not configured")
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return status, err
	}
	token := strings.TrimSpace(string(raw))
	if token == "" {
		return status, errors.New("agent token missing")
	}
	instance := fmt.Sprintf("tp-nr-%x", sha256.Sum256([]byte(tenant)))[:22]
	body, _ := json.Marshal(map[string]string{"instance_id": instance, "operation": operation})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://localhost/v1/applications/node-red", bytes.NewReader(body))
	if err != nil {
		return status, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	transport := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "unix", socket)
	}}
	defer transport.CloseIdleConnections()
	client := http.Client{Transport: transport, Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return status, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return status, errors.New("agent unavailable")
	}
	decoder := json.NewDecoder(io.LimitReader(resp.Body, 4097))
	if decoder.Decode(&status) != nil || decoder.Decode(new(any)) != io.EOF || len(status.Version) > 128 {
		return nodeRedStatus{}, errors.New("invalid agent status")
	}
	switch status.State {
	case "uninstalled", "enabled", "disabled", "failed":
		return status, nil
	}
	return nodeRedStatus{}, errors.New("invalid agent status")
}
