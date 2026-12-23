// Package legacywebhook adapts ThingsPanel's historical JSON/HMAC webhook.
package legacywebhook

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"encore.app/notification-adapters/sdk"
)

const (
	pluginID   = "thingspanel.legacywebhook"
	maxPayload = 1 << 20
	timeout    = 10 * time.Second
)

type Doer interface {
	Do(*http.Request) (*http.Response, error)
}

type Provider struct {
	publicOnly bool
	client     Doer
	origins    map[string]struct{}
}

// New retains strict origin pinning for configured deployments. With no
// configured origins, resolve and check public HTTP(S) destinations at dial time.
func New(allowedOrigins []string) (*Provider, error) {
	origins := make(map[string]struct{}, len(allowedOrigins))
	pinned := map[string][]net.IPAddr{}
	for _, raw := range allowedOrigins {
		u, err := parseOrigin(raw)
		if err != nil {
			return nil, errors.New("invalid webhook origin allowlist")
		}
		key := originKey(u)
		lookupCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		ips, err := net.DefaultResolver.LookupIPAddr(lookupCtx, u.Hostname())
		cancel()
		if err != nil || len(ips) == 0 {
			return nil, errors.New("webhook origin DNS resolution failed")
		}
		for _, ip := range ips {
			if !sdk.PublicUnicast(ip.IP) {
				return nil, errors.New("webhook origin resolves to a prohibited address")
			}
		}
		origins[key] = struct{}{}
		pinned[strings.ToLower(u.Host)] = append([]net.IPAddr(nil), ips...)
	}
	publicOnly := len(allowedOrigins) == 0
	dialer := &net.Dialer{Timeout: 3 * time.Second, KeepAlive: 30 * time.Second}
	transport := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			ips, ok := pinned[strings.ToLower(address)]
			host, port, splitErr := net.SplitHostPort(address)
			if splitErr != nil {
				return nil, errors.New("invalid webhook destination")
			}
			if publicOnly {
				if port != "443" && port != "80" {
					return nil, errors.New("invalid webhook port")
				}
				var err error
				ips, err = sdk.PublicDestinations(ctx, host)
				if err != nil {
					return nil, err
				}
			} else if !ok {
				return nil, errors.New("webhook destination is not pinned")
			}
			var last error
			for _, ip := range ips {
				conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.IP.String(), port))
				if err == nil {
					return conn, nil
				}
				last = err
			}
			return nil, last
		},
		TLSHandshakeTimeout: 3 * time.Second, ResponseHeaderTimeout: 5 * time.Second,
		DisableKeepAlives: true, MaxIdleConns: 0,
	}
	client := &http.Client{Transport: transport, Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &Provider{client: client, origins: origins, publicOnly: publicOnly}, nil
}

// newProvider is only used with explicitly injected local httptest clients.
func newProvider(client Doer, allowedOrigins []string) *Provider {
	origins := make(map[string]struct{}, len(allowedOrigins))
	for _, raw := range allowedOrigins {
		if u, err := parseOrigin(raw); err == nil {
			origins[originKey(u)] = struct{}{}
		}
	}
	return &Provider{client: client, origins: origins}
}

// Keep the registered 1.0.1 manifest byte-compatible with existing installations.
func (p *Provider) Manifest() sdk.Manifest {
	return sdk.Manifest{APIVersion: sdk.APIVersion, PluginID: pluginID, Name: "ThingsPanel legacy signed webhook", PluginVersion: "1.0.1",
		Channels: []string{"webhook"}, ContentModes: []string{"text"},
		ConfigSchema: map[string]any{"type": "object", "additionalProperties": false, "required": []string{"payload_url", "secret"}, "properties": map[string]any{
			"payload_url": map[string]any{"type": "string", "format": "uri", "description": "HTTPS endpoint under an operator-approved origin; stored as a secret."},
			"secret":      map[string]any{"type": "string", "minLength": 1},
		}},
		RecipientSchema: map[string]any{"type": "object", "additionalProperties": false, "required": []string{"kind", "address"}, "properties": map[string]any{"kind": map[string]any{"const": "webhook"}, "address": map[string]any{"const": "default"}}},
		SecretFields:    []string{"payload_url", "secret"}, IdentityFields: []string{"payload_url"}, Capabilities: sdk.Capabilities{DeliveryReceipts: false}}
}

func (p *Provider) Validate(ctx context.Context, req sdk.ValidateRequest) sdk.ValidateResult {
	var errs []sdk.FieldError
	if !onlyKeys(req.Config, "payload_url", "secret") {
		errs = append(errs, field("config", "unknown_field", "Configuration contains unsupported fields."))
	}
	target, ok := req.Config["payload_url"].(string)
	valid := ok && p.allowedURL(target) == nil
	if valid && p.publicOnly {
		u, _ := url.Parse(target)
		_, err := sdk.PublicDestinations(ctx, u.Hostname())
		valid = err == nil
	}
	if !valid {
		errs = append(errs, field("payload_url", "origin_not_allowed", "Use an allowed HTTP or HTTPS endpoint."))
	}
	secret, ok := req.Config["secret"].(string)
	if !ok || secret == "" {
		errs = append(errs, field("secret", "required", "A signing secret is required."))
	}
	return sdk.ValidateResult{Valid: len(errs) == 0, Errors: errs}
}

func (p *Provider) Health(context.Context) error {
	if p.client == nil || (!p.publicOnly && len(p.origins) == 0) {
		return errors.New("provider is not configured")
	}
	return nil
}

func (p *Provider) Send(ctx context.Context, req sdk.SendRequest) (sdk.SendResult, error) {
	if req.Channel != "webhook" || req.Recipient.Kind != "webhook" || req.Recipient.Address != "default" || req.Content.Kind != "text" {
		return rejected(req.DeliveryID, "unsupported_request", "The legacy webhook accepts one configured default target and JSON text."), nil
	}
	if !onlyKeys(req.Config, "payload_url", "secret") {
		return rejected(req.DeliveryID, "invalid_configuration", "The webhook configuration is invalid."), nil
	}
	endpoint, ok := req.Config["payload_url"].(string)
	if !ok || p.allowedURL(endpoint) != nil {
		return rejected(req.DeliveryID, "origin_not_allowed", "The webhook endpoint is not allowed."), nil
	}
	secret, ok := req.Config["secret"].(string)
	if !ok || secret == "" {
		return rejected(req.DeliveryID, "invalid_configuration", "The webhook configuration is invalid."), nil
	}
	if len(req.Content.Text) > maxPayload {
		return rejected(req.DeliveryID, "payload_too_large", "The webhook JSON payload exceeds the size limit."), nil
	}
	body, err := normalizeLegacyJSON(req.Content.Text)
	if err != nil {
		return rejected(req.DeliveryID, "invalid_payload", "The webhook payload must be a JSON object."), nil
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(body)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return rejected(req.DeliveryID, "invalid_request", "The webhook request could not be created."), nil
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	response, err := p.client.Do(request)
	if err != nil {
		return unknown(req.DeliveryID), nil
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 64<<10))
	if response.StatusCode >= 200 && response.StatusCode < 300 {
		return sdk.SendResult{DeliveryID: req.DeliveryID, Outcome: "accepted", ReceiptExpected: false}, nil
	}
	// The historical receiver may perform side effects before returning any
	// error status. No HTTP status is a safe basis for a second send.
	return unknown(req.DeliveryID), nil
}

func normalizeLegacyJSON(raw string) ([]byte, error) {
	var value map[string]any
	if err := json.Unmarshal([]byte(raw), &value); err != nil || value == nil {
		return nil, errors.New("invalid JSON object")
	}
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if err := e.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimSpace(b.Bytes()), nil
}

func (p *Provider) allowedURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.Fragment != "" || u.Host == "" {
		return errors.New("invalid endpoint")
	}
	if p.publicOnly {
		if u.Hostname() == "" || (u.Port() != "" && u.Port() != defaultPort(u.Scheme)) {
			return errors.New("invalid webhook destination")
		}
		return nil
	}
	if _, ok := p.origins[originKey(u)]; !ok {
		return errors.New("origin is not allowed")
	}
	return nil
}

func parseOrigin(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || u.Path != "" && u.Path != "/" || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("invalid origin")
	}
	if u.Port() == "" {
		u.Host = net.JoinHostPort(u.Hostname(), defaultPort(u.Scheme))
	}
	if u.Hostname() == "" {
		return nil, errors.New("invalid host")
	}
	return u, nil
}
func defaultPort(scheme string) string {
	if scheme == "http" {
		return "80"
	}
	return "443"
}

func originKey(u *url.URL) string {
	// An HTTPS grant must never allow plaintext delivery to the same host.
	port := u.Port()
	if port == "" {
		port = defaultPort(u.Scheme)
	}
	return u.Scheme + "://" + net.JoinHostPort(strings.ToLower(u.Hostname()), port)
}
func onlyKeys(m map[string]any, allowed ...string) bool {
	set := map[string]bool{}
	for _, k := range allowed {
		set[k] = true
	}
	for k := range m {
		if !set[k] {
			return false
		}
	}
	return true
}
func field(name, code, message string) sdk.FieldError {
	return sdk.FieldError{Field: name, Code: code, Message: message}
}
func rejected(id, code, message string) sdk.SendResult {
	return sdk.SendResult{DeliveryID: id, Outcome: "rejected", Error: &sdk.DeliveryError{Code: code, Message: message, Retryable: false}}
}
func unknown(id string) sdk.SendResult {
	return sdk.SendResult{DeliveryID: id, Outcome: "unknown", Error: &sdk.DeliveryError{Code: "submission_uncertain", Message: "Submission outcome is unknown; automatic retry is disabled.", Retryable: false}}
}
