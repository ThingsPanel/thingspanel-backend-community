package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"project/pkg/global"
)

var ErrNodeRedConflict = errors.New("notification event conflict")
var errNodeRedIntake = errors.New("notification intake not confirmed")

type NodeRedNotification struct {
	GroupID string `json:"groupId"`
	EventID string `json:"eventId"`
	Subject string `json:"subject"`
	Text    string `json:"text"`
}

func (n NodeRedNotification) Valid() bool {
	for _, field := range []struct {
		s   string
		max int
	}{{n.GroupID, 128}, {n.EventID, 128}, {n.Subject, 120}, {n.Text, 2000}} {
		if strings.TrimSpace(field.s) == "" || strings.ContainsRune(field.s, 0) || utf8.RuneCountInString(field.s) > field.max {
			return false
		}
	}
	return strings.TrimSpace(n.GroupID) == n.GroupID
}

// QueueNodeRedNotification uses the same tenant-scoped source lease as automation.
// The installation token never goes to the editor or the public ingress endpoint.
func QueueNodeRedNotification(ctx context.Context, tenant string, n NodeRedNotification) error {
	origin, err := notificationServiceOrigin(os.Getenv("NOTIFICATION_ENCORE_BASE_URL"))
	deployment := os.Getenv("NOTIFICATION_SOURCE_DEPLOYMENT_ID")
	identity := os.Getenv("NOTIFICATION_SERVICE_TOKEN")
	if err != nil || !validVerificationDeployment(deployment) || len(identity) < 32 || len(identity) > 8192 || strings.ContainsAny(identity, " \t\r\n") || global.REDIS == nil || tenant == "" || !n.Valid() {
		return errNodeRedIntake
	}
	roots, err := loadNotificationRoots(os.Getenv("NOTIFICATION_ENCORE_CA_FILE"))
	if err != nil {
		return errNodeRedIntake
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	client := http.Client{Transport: &http.Transport{DisableKeepAlives: true, TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	post := func(path, token, key string, body, out any, want int) error {
		raw, err := json.Marshal(body)
		if err != nil {
			return errNodeRedIntake
		}
		dest := *origin
		dest.Path = path
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, dest.String(), bytes.NewReader(raw))
		if err != nil {
			return errNodeRedIntake
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		if key == "" {
			req.Header.Set("X-Notification-Deployment", deployment)
		} else {
			req.Header.Set("Idempotency-Key", key)
		}
		resp, err := client.Do(req)
		if err != nil {
			return errNodeRedIntake
		}
		defer resp.Body.Close()
		if key != "" && resp.StatusCode == http.StatusConflict {
			return ErrNodeRedConflict
		}
		if resp.StatusCode != want {
			return errNodeRedIntake
		}
		payload, err := io.ReadAll(io.LimitReader(resp.Body, 65537))
		if err != nil || len(payload) > 65536 || json.Unmarshal(payload, out) != nil {
			return errNodeRedIntake
		}
		return nil
	}
	var lease struct {
		Code int
		Data struct {
			Credential, TenantID, DeploymentID, Purpose string
			ExpiresAt                                   time.Time
		}
	}
	err = post("/internal/notification/source-credentials", identity, "", map[string]string{"tenantId": tenant, "purpose": "source"}, &lease, 200)
	l := lease.Data
	if err != nil || lease.Code != 200 || l.TenantID != tenant || l.DeploymentID != deployment || l.Purpose != "source" || len(l.Credential) < 32 || len(l.Credential) > 8192 || strings.ContainsAny(l.Credential, " \t\r\n") || !l.ExpiresAt.After(time.Now().Add(time.Minute)) || l.ExpiresAt.After(time.Now().Add(20*time.Minute)) {
		return errNodeRedIntake
	}

	// Core includes timestamps in the intent digest. Freeze only the time across
	// concurrent retries, leaving content conflicts for the Core to reject.
	hash := func(v string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(v)))[:32] }
	event := hash("node-red:event:" + n.EventID)
	action := hash("node-red:policy:" + n.GroupID)
	key := "node-red-" + event + "-" + action
	stamp := "nr:time:" + hash(deployment+"\x00"+tenant) + ":" + key
	if err := global.REDIS.SetNX(ctx, stamp, time.Now().UTC().Format(time.RFC3339Nano), 24*time.Hour).Err(); err != nil {
		return errNodeRedIntake
	}
	raw, err := global.REDIS.Get(ctx, stamp).Result()
	if err != nil {
		return errNodeRedIntake
	}
	occurred, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return errNodeRedIntake
	}
	body := map[string]any{
		"schemaVersion": "1.0", "sourceDeploymentId": deployment, "tenantId": tenant, "notificationGroupId": n.GroupID,
		"sourceEventId": event, "actionId": action, "occurredAt": raw, "expiresAt": occurred.Add(24 * time.Hour).Format(time.RFC3339Nano),
		"payload": map[string]any{"subject": n.Subject, "text": n.Text, "variables": map[string]string{"nodeRedEventId": n.EventID, "sourceType": "automation"}},
	}
	var result struct {
		Code int
		Data struct {
			Accepted                     bool
			NotificationID, IntakeStatus string
			DeliveryIDs                  []string
		}
	}
	if err := post("/api/v2/notification-ingress/events", l.Credential, key, body, &result, 202); err != nil {
		return err
	}
	if result.Code != 200 || !result.Data.Accepted || result.Data.IntakeStatus != "ready" || result.Data.NotificationID == "" || len(result.Data.DeliveryIDs) == 0 {
		return errNodeRedIntake
	}
	return nil
}
