package platformconfig

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode"
)

type ConnectionPluginRequest struct {
	Tenant        string `json:"tenant"`
	Device        string `json:"device"`
	Configuration string `json:"configuration"`
	Protocol      string `json:"protocol"`
	Kind          string `json:"kind"`
}

type LoginRequirement struct {
	Label    string `json:"label"`
	Type     string `json:"type"`
	Required bool   `json:"required"`
}

type ConnectionPluginResponse struct {
	Endpoint string             `json:"endpoint"`
	Fields   []LoginRequirement `json:"fields"`
}

type pluginLoginField struct {
	Label    string `json:"label"`
	Type     string `json:"type"`
	Validate struct {
		Required bool `json:"required"`
	} `json:"validate"`
	Array []pluginLoginField `json:"array"`
}

func loginRequirements(raw []byte) []LoginRequirement {
	var envelope struct {
		Code int                `json:"code"`
		Data []pluginLoginField `json:"data"`
	}
	if json.Unmarshal(raw, &envelope) != nil || envelope.Code != 200 || len(envelope.Data) > 64 {
		return nil
	}
	var out []LoginRequirement
	for _, field := range envelope.Data {
		fields := []pluginLoginField{field}
		if field.Type == "table" {
			fields = field.Array
		}
		for _, f := range fields {
			if len(out) >= 64 || (f.Type != "input" && f.Type != "select") || strings.TrimSpace(f.Label) == "" || !validConfigText(f.Label, 100) || strings.IndexFunc(f.Label, unicode.IsControl) >= 0 {
				return nil
			}
			out = append(out, LoginRequirement{Label: f.Label, Type: f.Type, Required: f.Validate.Required})
		}
	}
	return out
}

//encore:api private
func (s *Service) ReadConnectionPlugin(ctx context.Context, in *ConnectionPluginRequest) (*ConnectionPluginResponse, error) {
	out := &ConnectionPluginResponse{}
	if in.Tenant == "" || in.Device == "" || in.Configuration == "" || in.Protocol == "" || (in.Kind != "1" && in.Kind != "2") {
		return out, nil
	}
	plugin, err := s.login.ConnectionPlugin(ctx, in.Tenant, in.Device, in.Configuration, in.Protocol, in.Kind)
	if err != nil || !approvedProtocolHost(in.Protocol, plugin.Host) {
		return out, nil
	}
	// Only expose a public listener host and port. Configuration URLs can
	// include path tokens, user info or private management query parameters.
	address := strings.TrimSpace(plugin.Address)
	host, port, splitErr := net.SplitHostPort(address)
	n, parseErr := strconv.ParseUint(port, 10, 16)
	if splitErr == nil && parseErr == nil && n > 0 && host != "" && len(address) <= 1024 && !strings.ContainsAny(host, "/?#@%\\") && strings.IndexFunc(host, unicode.IsSpace) < 0 && strings.IndexFunc(host, unicode.IsControl) < 0 && address != plugin.Host {
		out.Endpoint = address
	}
	q := url.Values{"protocol_type": {in.Protocol}, "device_type": {in.Kind}, "form_type": {"VCR"}}
	u := url.URL{Scheme: "http", Host: plugin.Host, Path: "/api/v1/form/config", RawQuery: q.Encode()}
	client := http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return out, nil
	}
	res, err := client.Do(req)
	if err != nil {
		return out, nil
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return out, nil
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, 65537))
	if err == nil && len(raw) <= 65536 {
		out.Fields = loginRequirements(raw)
	}
	return out, nil
}
func approvedProtocolHost(protocol, host string) bool {
	if strings.ContainsAny(host, "@/?#%\\ \t\r\n") {
		return false
	}
	name, port, err := net.SplitHostPort(host)
	var endpoints map[string]string
	if err != nil || name == "" || port == "" || json.Unmarshal([]byte(os.Getenv("TP_PLUGIN_HTTP_ENDPOINTS")), &endpoints) != nil || endpoints[protocol] != host {
		return false
	}
	return true
}
