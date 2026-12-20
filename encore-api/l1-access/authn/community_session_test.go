package authn

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"encore.dev/beta/errs"
)

func TestCheckCommunitySessionAcceptsMatchingActiveSession(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != communitySessionPath {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("x-token"); got != "signed-token" {
			t.Errorf("unexpected x-token header: %q", got)
		}
		_, _ = fmt.Fprint(w, `{"code":200,"data":{"id":"user-1","tenant_id":"tenant-1","authority":"TENANT_USER","status":"N"}}`)
	}))
	defer server.Close()

	if err := checkCommunitySession(context.Background(), server.URL, "signed-token", sessionTestIdentity()); err != nil {
		t.Fatalf("matching active session was rejected: %v", err)
	}
}

func TestCheckCommunitySessionRejectsRevokedAndInvalidBusinessResponses(t *testing.T) {
	tests := []struct {
		name       string
		statusCode int
		body       string
		wantCode   errs.ErrCode
	}{
		{name: "revoked", statusCode: http.StatusUnauthorized, body: `{"code":40102}`, wantCode: errs.Unauthenticated},
		{name: "dependency failure", statusCode: http.StatusServiceUnavailable, wantCode: errs.Unavailable},
		{name: "backend endpoint missing", statusCode: http.StatusNotFound, wantCode: errs.Unavailable},
		{name: "business error", statusCode: http.StatusOK, body: `{"code":40102,"data":{"id":"user-1","tenant_id":"tenant-1","authority":"TENANT_USER","status":"N"}}`, wantCode: errs.Unavailable},
		{name: "missing data", statusCode: http.StatusOK, body: `{"code":200}`, wantCode: errs.Unavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tt.statusCode)
				_, _ = fmt.Fprint(w, tt.body)
			}))
			defer server.Close()

			err := checkCommunitySession(context.Background(), server.URL, "signed-token", sessionTestIdentity())
			requireCommunitySessionError(t, err, tt.wantCode)
		})
	}
}

func TestCheckCommunitySessionRejectsIdentityRoleAndStatusMismatch(t *testing.T) {
	users := []string{
		`{"id":"user-1","tenant_id":"other-tenant","authority":"TENANT_USER","status":"N"}`,
		`{"id":"user-1","tenant_id":"tenant-1","authority":"TENANT_ADMIN","status":"N"}`,
		`{"id":"user-1","tenant_id":"tenant-1","authority":"TENANT_USER","status":"F"}`,
	}
	for i, user := range users {
		t.Run(fmt.Sprintf("mismatch-%d", i), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprintf(w, `{"code":200,"data":%s}`, user)
			}))
			defer server.Close()
			err := checkCommunitySession(context.Background(), server.URL, "signed-token", sessionTestIdentity())
			requireCommunitySessionError(t, err, errs.Unauthenticated)
		})
	}
}

func TestCheckCommunitySessionDoesNotForwardTokenOnRedirect(t *testing.T) {
	targetCalls := 0
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetCalls++
		if r.Header.Get("x-token") != "" {
			t.Error("token was forwarded to redirect target")
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", target.URL+communitySessionPath)
		w.WriteHeader(http.StatusFound)
	}))
	defer redirect.Close()

	if err := checkCommunitySession(context.Background(), redirect.URL, "sensitive-token", sessionTestIdentity()); err == nil {
		t.Fatal("redirect response was accepted")
	}
	if targetCalls != 0 {
		t.Fatalf("redirect target was called %d times", targetCalls)
	}
}

func TestCheckCommunitySessionDoesNotExposeTokenOrResponseBody(t *testing.T) {
	const token = "sensitive-token-value"
	const privateBody = "private-response-body"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `{"code":50001,"message":%q}`, token+privateBody)
	}))
	defer server.Close()

	var logs bytes.Buffer
	logger := log.Default()
	previousOutput := logger.Writer()
	logger.SetOutput(&logs)
	defer logger.SetOutput(previousOutput)

	err := checkCommunitySession(context.Background(), server.URL, token, sessionTestIdentity())
	requireCommunitySessionError(t, err, errs.Unavailable)
	var sessionErr *errs.Error
	errors.As(err, &sessionErr)
	for _, secret := range []string{token, privateBody} {
		if strings.Contains(sessionErr.Message, secret) || strings.Contains(logs.String(), secret) {
			t.Fatalf("failure leaked sensitive value %q", secret)
		}
	}
}

func TestCheckCommunitySessionRejectsInvalidBaseURLAndOversizedBody(t *testing.T) {
	for _, rawURL := range []string{
		"ftp://community.example",
		"https://user:password@community.example",
		"https://community.example?token=secret",
		"https://community.example/#fragment",
		"https://community.example/prefix",
	} {
		if _, err := communitySessionEndpoint(rawURL); err == nil {
			t.Errorf("accepted unsafe base URL %q", rawURL)
		}
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, strings.Repeat("x", communitySessionMaxBody+1))
	}))
	defer server.Close()
	if err := checkCommunitySession(context.Background(), server.URL, "signed-token", sessionTestIdentity()); err == nil {
		t.Fatal("oversized response body was accepted")
	}
}

func TestCheckCommunitySessionHonorsCancellationAndNetworkFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	requireCommunitySessionError(t, checkCommunitySession(ctx, server.URL, "signed-token", sessionTestIdentity()), errs.Unavailable)
	server.Close()

	requireCommunitySessionError(t, checkCommunitySession(context.Background(), server.URL, "signed-token", sessionTestIdentity()), errs.Unavailable)
}

func requireCommunitySessionError(t *testing.T, err error, want errs.ErrCode) {
	t.Helper()
	var sessionErr *errs.Error
	if !errors.As(err, &sessionErr) || sessionErr.Code != want {
		t.Fatalf("error = %v, want %v", err, want)
	}
}

func sessionTestIdentity() *Data {
	return &Data{UserID: "user-1", TenantID: "tenant-1", Roles: []string{"TENANT_USER"}}
}

func TestCommunitySessionSlowResponseThenRevocation(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) != 1 {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		time.Sleep(2200 * time.Millisecond)
		fmt.Fprint(w, `{"code":200,"data":{"id":"user-1","tenant_id":"tenant-1","authority":"TENANT_USER","status":"N"}}`)
	}))
	defer server.Close()
	if err := checkCommunitySession(context.Background(), server.URL, "same-token", sessionTestIdentity()); err != nil {
		t.Fatal(err)
	}
	requireCommunitySessionError(t, checkCommunitySession(context.Background(), server.URL, "same-token", sessionTestIdentity()), errs.Unauthenticated)
}

func TestCommunitySessionStalledVerifierFailsClosed(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(10 * time.Second):
			t.Error("client failed to cancel stalled verification")
		}
	}))
	defer server.Close()
	requireCommunitySessionError(t, checkCommunitySession(context.Background(), server.URL, "token", sessionTestIdentity()), errs.Unavailable)
}
