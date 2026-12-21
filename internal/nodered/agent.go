package nodered

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type instanceStatus struct {
	State   string `json:"state"`
	Version string `json:"version"`
}

// Agent credentials and host paths are local configuration. They never come from the browser.
func agentOperation(ctx context.Context, instance, operation string) (instanceStatus, error) {
	var reply instanceStatus
	socket, file := os.Getenv("TP_AGENT_SOCKET"), os.Getenv("TP_AGENT_TOKEN_FILE")
	if dedicated := os.Getenv("TP_NODE_RED_AGENT_SOCKET"); dedicated != "" {
		socket, file = dedicated, os.Getenv("TP_NODE_RED_AGENT_TOKEN_FILE")
	}
	if !filepath.IsAbs(socket) || !filepath.IsAbs(file) {
		return reply, errors.New("agent configuration missing")
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return reply, err
	}
	token := strings.TrimSpace(string(raw))
	if token == "" {
		return reply, errors.New("missing agent token")
	}
	payload, err := json.Marshal(map[string]string{"instance_id": instance, "operation": operation})
	if err != nil {
		return reply, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://localhost/v1/applications/node-red", bytes.NewReader(payload))
	if err != nil {
		return reply, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	transport := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "unix", socket)
	}}
	client := http.Client{Transport: transport, Timeout: 150 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return reply, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return reply, errors.New("application agent failed")
	}
	if err = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&reply); err != nil {
		return reply, err
	}
	switch reply.State {
	case "uninstalled", "enabled", "disabled", "failed":
		return reply, nil
	}
	return instanceStatus{}, errors.New("invalid agent state")
}
