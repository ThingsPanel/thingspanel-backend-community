package notification

import (
	"context"
	"encore.app/l1-access/authn"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

type directoryTransport struct {
	endpoint string
	client   *http.Client
}

type DirectoryOptions struct {
	AllowHTTPTestEndpoint bool
	TestMode              bool
	Timeout               time.Duration
}

func newDirectoryTransport(endpoint string, options DirectoryOptions) (*directoryTransport, error) {
	parsed, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil || parsed == nil || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.Hostname() == "" || parsed.Path != "" {
		return nil, ErrLegacyDirectoryUnavailable
	}
	if parsed.Scheme != "https" && !(options.TestMode && options.AllowHTTPTestEndpoint && parsed.Scheme == "http" && legacyLoopback(parsed.Hostname())) {
		return nil, ErrLegacyDirectoryUnavailable
	}
	if options.Timeout <= 0 || options.Timeout > 10*time.Second {
		options.Timeout = 3 * time.Second
	}
	transport := &http.Transport{Proxy: nil, TLSHandshakeTimeout: options.Timeout, ResponseHeaderTimeout: options.Timeout}
	return &directoryTransport{
		endpoint: strings.TrimRight(parsed.String(), "/"),
		client:   &http.Client{Transport: transport, Timeout: options.Timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}, nil
}

func legacyLoopback(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	parsed, err := netip.ParseAddr(host)
	return err == nil && parsed.IsLoopback()
}

func (s *ManagementService) verifiedPrincipal(ctx context.Context, data *authn.Data, bearer string) (UserPrincipal, error) {
	if principal, ok := ctx.Value(verifiedUserPrincipalContextKey{}).(UserPrincipal); ok {
		if data != nil && (data.UserID != principal.UserID || data.TenantID != principal.TenantID || !containsRole(data.Roles, principal.Roles[0])) {
			return UserPrincipal{}, ErrIdentityUnauthorized
		}
		return principal, nil
	}
	principal, err := s.VerifyUser(ctx, bearer)
	if err != nil {
		return UserPrincipal{}, ErrIdentityUnauthorized
	}
	if data != nil && (data.UserID != principal.UserID || data.TenantID != principal.TenantID || !containsRole(data.Roles, principal.Roles[0])) {
		return UserPrincipal{}, ErrIdentityUnauthorized
	}
	return principal, nil
}

type verifiedUserPrincipalContextKey struct{}

func withVerifiedUserPrincipal(ctx context.Context, principal UserPrincipal) context.Context {
	return context.WithValue(ctx, verifiedUserPrincipalContextKey{}, principal)
}

func (s *ManagementService) VerifyUser(ctx context.Context, bearer string) (UserPrincipal, error) {
	if s == nil || s.sessions == nil || s.privacy == nil || s.privacy.Check() != nil {
		return UserPrincipal{}, ErrIdentityUnauthorized
	}
	raw, e := normalizeBearer(bearer)
	if e != nil {
		return UserPrincipal{}, ErrIdentityUnauthorized
	}
	return s.sessions.CheckUserSession(ctx, raw)
}

func containsRole(roles []string, target string) bool {
	for _, role := range roles {
		if canonicalAuthority(role) == canonicalAuthority(target) {
			return true
		}
	}
	return false
}

func scopesForAuthority(authority string) []string {
	switch strings.ToUpper(strings.TrimSpace(authority)) {
	case "SYS_ADMIN":
		return []string{"notification:read", "notification:manage", "notification:send", "notification:send_test", "notification:plugin:manage"}
	case "TENANT_ADMIN":
		return []string{"notification:read", "notification:manage", "notification:send", "notification:send_test"}
	case "TENANT_USER":
		return []string{"notification:read"}
	default:
		return nil
	}
}

func canonicalAuthority(role string) string {
	switch strings.ToUpper(strings.TrimSpace(role)) {
	case "PLATFORM_ADMIN":
		return "SYS_ADMIN"
	case "TENANT_VIEWER":
		return "TENANT_USER"
	default:
		return strings.ToUpper(strings.TrimSpace(role))
	}
}
