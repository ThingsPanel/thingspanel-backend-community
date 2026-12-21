package automationbridge

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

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

func (c *Client) Notify(ctx context.Context, tenant string, n NodeRedNotification, at time.Time) (string, int) {
	resp, err := c.post(ctx, "/internal/automation/node-red-notification", tenant, struct {
		NodeRedNotification
		OccurredAt time.Time `json:"occurredAt"`
	}{n, at})
	if err != nil {
		return "", http.StatusBadGateway
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case 400, 403, 409, 422, 503:
		return "", resp.StatusCode
	case http.StatusOK:
		var receipt struct{ Status, EventID, NotificationID string }
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 65537))
		if err == nil && len(raw) <= 65536 && json.Unmarshal(raw, &receipt) == nil && receipt.Status == "accepted" && receipt.EventID == n.EventID && strings.TrimSpace(receipt.NotificationID) != "" {
			return receipt.NotificationID, http.StatusOK
		}
	}
	return "", http.StatusBadGateway
}
