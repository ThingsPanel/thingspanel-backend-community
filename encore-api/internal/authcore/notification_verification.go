package authcore

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
)

var errVerificationDelivery = errors.New("verification delivery unavailable")

type verificationSender func(context.Context, string, string, bool, time.Time) error

// Check configuration before replacing a previously issued code in Redis.
func newVerificationSender() (verificationSender, error) {
	origin, err := notificationServiceOrigin(os.Getenv("NOTIFICATION_ENCORE_BASE_URL"))
	token := os.Getenv("NOTIFICATION_VERIFICATION_TOKEN")
	deployment := os.Getenv("NOTIFICATION_SOURCE_DEPLOYMENT_ID")
	if err != nil || !validVerificationDeployment(deployment) || len(token) < 32 || len(token) > 8192 ||
		strings.ContainsAny(token, " \t\r\n") || token == os.Getenv("NOTIFICATION_SERVICE_TOKEN") ||
		token == os.Getenv("NOTIFICATION_MEMBER_READER_TOKEN") {
		return nil, errVerificationDelivery
	}
	client, err := notificationHTTPClient()
	if err != nil {
		return nil, err
	}
	origin.Path = "/internal/notification/verification-email"
	return func(ctx context.Context, email, code string, register bool, expiresAt time.Time) error {
		purpose := "reset_password"
		if register {
			purpose = "register"
		}
		data, err := json.Marshal(map[string]string{
			"requestId": uuid.NewString(), "email": email, "code": code,
			"purpose": purpose, "expiresAt": expiresAt.UTC().Format(time.RFC3339Nano),
		})
		if err != nil {
			return errVerificationDelivery
		}
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, origin.String(), bytes.NewReader(data))
		if err != nil {
			return errVerificationDelivery
		}
		request.GetBody = nil
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Authorization", "Bearer "+token)
		request.Header.Set("X-Notification-Deployment", deployment)
		response, err := client.Do(request)
		if err != nil {
			return errVerificationDelivery
		}
		defer response.Body.Close()
		if response.StatusCode != http.StatusNoContent {
			return errVerificationDelivery
		}
		return nil
	}, nil
}

func notificationServiceOrigin(base string) (*url.URL, error) {
	u, err := url.Parse(base)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return nil, errors.New("notification origin invalid")
	}
	ip := net.ParseIP(u.Hostname())
	if u.Scheme != "https" && !(u.Scheme == "http" && ip != nil && ip.IsLoopback()) {
		return nil, errors.New("notification identity transport requires TLS")
	}
	return u, nil
}

func validVerificationDeployment(value string) bool {
	if len(value) == 0 || len(value) > 128 {
		return false
	}
	for _, c := range value {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("._:-", c)) {
			return false
		}
	}
	return true
}

func notificationHTTPClient() (*http.Client, error) {
	roots, err := loadNotificationRoots(os.Getenv("NOTIFICATION_ENCORE_CA_FILE"))
	if err != nil {
		return nil, errVerificationDelivery
	}

	client := &http.Client{
		Timeout: 18 * time.Second,
		Transport: &http.Transport{
			DisableKeepAlives: true,
			TLSClientConfig:   &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots},
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return client, nil
}
