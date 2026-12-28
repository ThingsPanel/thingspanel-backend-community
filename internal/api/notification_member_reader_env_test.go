package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"project/pkg/endpoint"
)

func TestNotificationMemberReaderEnvironmentFailsClosed(t *testing.T) {

	t.Setenv("NOTIFICATION_MEMBER_READER_TOKEN", "")
	t.Setenv("NOTIFICATION_MEMBER_READER_DEPLOYMENTS", "deployment-a")

	reader := NewNotificationMemberReaderFromEnv()
	engine := endpoint.NewScope()
	engine.GET("/api/v1/notification/source-members/:id", reader.GetMemberContact)
	response := httptest.NewRecorder()
	engine.HTTPHandler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/notification/source-members/member-a?tenantId=tenant-a&contactField=email", nil))
	if response.Code != http.StatusNotFound {
		t.Fatalf("missing private reader token did not disable route: status=%d", response.Code)
	}
}

func TestNotificationMemberReaderEnvironmentParsesDeploymentIdentity(t *testing.T) {

	t.Setenv("NOTIFICATION_MEMBER_READER_TOKEN", "0123456789abcdef0123456789abcdef")
	t.Setenv("NOTIFICATION_MEMBER_READER_DEPLOYMENTS", "deployment-a, deployment-b")

	reader := NewNotificationMemberReaderFromEnv()
	engine := endpoint.NewScope()
	engine.GET("/api/v1/notification/source-members/:id", reader.GetMemberContact)
	response := httptest.NewRecorder()
	engine.HTTPHandler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/notification/source-members/member-a?tenantId=tenant-a&contactField=email", nil))
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("configured route did not reach authentication: status=%d", response.Code)
	}

	t.Setenv("NOTIFICATION_MEMBER_READER_DEPLOYMENTS", "deployment-a,,deployment-b")
	reader = NewNotificationMemberReaderFromEnv()
	engine = endpoint.NewScope()
	engine.GET("/api/v1/notification/source-members/:id", reader.GetMemberContact)
	response = httptest.NewRecorder()
	engine.HTTPHandler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/notification/source-members/member-a?tenantId=tenant-a&contactField=email", nil))
	if response.Code != http.StatusNotFound {
		t.Fatalf("malformed allowlist did not disable route: status=%d", response.Code)
	}
}
