package authn

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"encore.dev/beta/errs"
)

const (
	communitySessionPath       = "/api/v1/auth/session-status"
	communitySessionTimeout    = 5 * time.Second
	communitySessionMaxBody    = 256 << 10
	communitySessionRejectText = "invalid or expired token"
)

// Keep a small warm pool for parallel page reads, independent of other
// upstreams. Only connections are reused, never authorization decisions.
var communitySessionClient = func() *http.Client {
	transport := &http.Transport{
		Proxy:        http.ProxyFromEnvironment,
		DialContext:  (&net.Dialer{Timeout: communitySessionTimeout, KeepAlive: 30 * time.Second}).DialContext,
		MaxIdleConns: 16, MaxIdleConnsPerHost: 16,
		IdleConnTimeout:   60 * time.Second,
		ForceAttemptHTTP2: true,
	}
	return &http.Client{
		Transport: transport,
		Timeout:   communitySessionTimeout,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}()

type communitySessionEnvelope struct {
	Code *int            `json:"code"`
	Data json.RawMessage `json:"data"`
}

type communitySessionUser struct {
	ID        string `json:"id"`
	TenantID  string `json:"tenant_id"`
	Authority string `json:"authority"`
	Status    string `json:"status"`
}

// checkCommunitySession verifies the signed token against the configured
// Community endpoint on every request. It deliberately does not cache success.
func checkCommunitySession(ctx context.Context, baseURL, token string, expected *Data) error {
	endpoint, err := communitySessionEndpoint(baseURL)
	if err != nil {
		return unavailableCommunitySession("configuration")
	}
	if ctx == nil || strings.TrimSpace(token) == "" || expected == nil ||
		strings.TrimSpace(expected.UserID) == "" || len(expected.Roles) != 1 || strings.TrimSpace(expected.Roles[0]) == "" ||
		(expected.TenantID == "" && expected.Roles[0] != "SYS_ADMIN") || strings.TrimSpace(expected.TenantID) != expected.TenantID {
		return rejectCommunitySession("identity")
	}
	platformWithoutTenant := expected.TenantID == "" && expected.Roles[0] == "SYS_ADMIN"

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return unavailableCommunitySession("request")
	}
	request.Header.Set("x-token", token)

	response, err := communitySessionClient.Do(request)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return unavailableCommunitySession("timeout")
		}
		if ctx.Err() != nil {
			return unavailableCommunitySession("cancelled")
		}
		return unavailableCommunitySession("transport")
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusUnauthorized {
		return rejectCommunitySession("http_status")
	}
	if response.StatusCode != http.StatusOK {
		return unavailableCommunitySession("http_status")
	}

	body, err := io.ReadAll(io.LimitReader(response.Body, communitySessionMaxBody+1))
	if err != nil || len(body) > communitySessionMaxBody {
		return unavailableCommunitySession("response_body")
	}
	var envelope communitySessionEnvelope
	if err := json.Unmarshal(body, &envelope); err != nil || envelope.Code == nil || (*envelope.Code != 200 && *envelope.Code != 0) || len(envelope.Data) == 0 || string(envelope.Data) == "null" {
		return unavailableCommunitySession("response_envelope")
	}
	var user communitySessionUser
	if err := json.Unmarshal(envelope.Data, &user); err != nil {
		return unavailableCommunitySession("response_data")
	}
	if platformWithoutTenant {
		var fields map[string]json.RawMessage
		if json.Unmarshal(envelope.Data, &fields) != nil {
			return unavailableCommunitySession("response_data")
		}
		// The current identity owner returns nullable tenant_id; authcore uses
		// COALESCE for that same field. An explicit empty/null tenant is valid
		// only for the exact active SYS_ADMIN echoed by the current session.
		// An omitted field or whitespace is not a confirmed platform identity.
		if _, present := fields["tenant_id"]; !present || user.TenantID != "" || user.Authority != "SYS_ADMIN" || user.ID != expected.UserID || user.Status != "N" {
			return rejectCommunitySession("platform_identity_or_status")
		}
	}
	if strings.TrimSpace(user.ID) != strings.TrimSpace(expected.UserID) ||
		strings.TrimSpace(user.TenantID) != strings.TrimSpace(expected.TenantID) ||
		strings.TrimSpace(user.Authority) != strings.TrimSpace(expected.Roles[0]) ||
		strings.TrimSpace(user.Status) != "N" {
		return rejectCommunitySession("identity_or_status")
	}
	return nil
}

func communitySessionEndpoint(baseURL string) (string, error) {
	base, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || base == nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" ||
		base.User != nil || base.RawQuery != "" || base.ForceQuery || base.Fragment != "" || base.RawFragment != "" ||
		(base.Path != "" && base.Path != "/") || base.Opaque != "" {
		return "", errors.New("invalid Community session base URL")
	}
	base.Path = communitySessionPath
	base.RawPath = ""
	return base.String(), nil
}

func rejectCommunitySession(reason string) error {
	// Keep logs useful without exposing the bearer token or any response data.
	log.Printf("[ERROR] legacy JWT Community session check failed: %s", reason)
	return &errs.Error{Code: errs.Unauthenticated, Message: communitySessionRejectText}
}

func unavailableCommunitySession(reason string) error {
	log.Printf("[ERROR] legacy JWT Community session check unavailable: %s", reason)
	return &errs.Error{Code: errs.Unavailable, Message: "session verification unavailable"}
}
