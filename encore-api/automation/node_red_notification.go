package automation

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"encore.app/automation/ports"
)

type nodeRedNotification struct {
	GroupID    string    `json:"groupId"`
	EventID    string    `json:"eventId"`
	Subject    string    `json:"subject"`
	Text       string    `json:"text"`
	OccurredAt time.Time `json:"occurredAt"`
}

func (n nodeRedNotification) valid(now time.Time) bool {
	for _, field := range []struct {
		s   string
		max int
	}{{n.GroupID, 128}, {n.EventID, 128}, {n.Subject, 120}, {n.Text, 2000}} {
		if strings.TrimSpace(field.s) == "" || strings.ContainsRune(field.s, 0) || utf8.RuneCountInString(field.s) > field.max {
			return false
		}
	}
	return strings.TrimSpace(n.GroupID) == n.GroupID && n.OccurredAt.After(now.Add(-24*time.Hour)) && !n.OccurredAt.After(now.Add(time.Minute))
}

func (n nodeRedNotification) intent(tenant string) ports.NotificationRequest {
	hash := func(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s)))[:32] }
	event, action := hash("node-red:event:"+n.EventID), hash("node-red:policy:"+n.GroupID)
	return ports.NotificationRequest{
		TenantID: tenant, PolicyID: n.GroupID, SourceEventID: event, ActionID: action,
		IdempotencyKey: "node-red-" + event + "-" + action,
		Subject:        n.Subject, Text: n.Text, OccurredAt: n.OccurredAt, ExpiresAt: n.OccurredAt.Add(24 * time.Hour),
		Variables: map[string]any{"nodeRedEventId": n.EventID, "sourceType": "automation"},
	}
}

func nodeRedIntakeStatus(result ports.NotificationResult) int {
	switch result.HTTPStatus {
	case http.StatusConflict:
		return http.StatusConflict
	case http.StatusUnauthorized, http.StatusServiceUnavailable:
		return http.StatusServiceUnavailable
	case http.StatusForbidden:
		return http.StatusForbidden
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		return http.StatusUnprocessableEntity
	}
	if result.State == ports.NotificationFailed || result.IntakeStatus == "blocked" || result.IntakeStatus == "rejected" {
		return http.StatusUnprocessableEntity
	}
	if result.State != ports.NotificationAccepted || result.HTTPStatus != http.StatusAccepted || result.ResponseCode != 200 || result.IntakeStatus != "ready" || len(result.DeliveryIDs) == 0 {
		return http.StatusBadGateway
	}
	for _, id := range append([]string{result.NotificationID}, result.DeliveryIDs...) {
		if id == "" || strings.TrimSpace(id) != id || strings.ContainsAny(id, "\r\n\t\x00") {
			return http.StatusBadGateway
		}
	}
	return http.StatusOK
}

// NodeRedNotification accepts only authenticated community owner requests.
//
//encore:api public raw method=POST path=/internal/automation/node-red-notification
func (s *Service) NodeRedNotification(w http.ResponseWriter, r *http.Request) {
	tenant, ok := authorizeOwnerUplink(r)
	if !ok {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	var n nodeRedNotification
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&n) != nil || decoder.Decode(new(any)) != io.EOF || !n.valid(time.Now()) {
		http.Error(w, "invalid notification", http.StatusBadRequest)
		return
	}
	rt, err := s.rtOrErr()
	if err != nil || rt.NotificationOwner() == nil {
		http.Error(w, "notification unavailable", http.StatusServiceUnavailable)
		return
	}
	result, err := rt.NotificationOwner().Submit(r.Context(), n.intent(tenant))
	if err != nil {
		http.Error(w, "notification unavailable", http.StatusServiceUnavailable)
		return
	}
	if status := nodeRedIntakeStatus(result); status != http.StatusOK {
		http.Error(w, http.StatusText(status), status)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"status": "accepted", "eventId": n.EventID, "notificationId": result.NotificationID})
}
