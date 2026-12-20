package notification

import (
	"encore.app/l3-core/notification/contract"
	"io"
	"net/http"
	"strings"
)

//encore:api public raw method=GET,POST path=/api/v2/notification-templates
func (s *Service) TemplateCatalogV2(w http.ResponseWriter, r *http.Request) { s.api.ServeHTTP(w, r) }

//encore:api public raw method=GET,POST,PUT path=/api/v2/notification-templates/*path
func (s *Service) TemplateItemsV2(w http.ResponseWriter, r *http.Request) { s.api.ServeHTTP(w, r) }

const templateRoot = "/api/v2/notification-templates"

func (h *NotificationHTTPHandler) ServeTemplateCatalog(w http.ResponseWriter, r *http.Request, principal UserPrincipal) bool {
	if r == nil {
		return false
	}
	path := strings.TrimSuffix(r.URL.Path, "/")
	if path != templateRoot && !strings.HasPrefix(path, templateRoot+"/") {
		return false
	}
	setGroupHTTPHeaders(w)
	scope := "notification:read"
	if r.Method != "GET" && path != templateRoot+"/preview" {
		scope = "notification:manage"
	}
	err := requireNotificationScope(principal, scope)
	if !containsRole(principal.Roles, "TENANT_ADMIN") || err != nil {
		status := 403
		reason := "forbidden"
		if principal.UserID == "" {
			status = 401
			reason = "authentication_required"
		}
		writeNotificationFailure(w, r, coreFailure(status, reason))
		return true
	}
	if h == nil || h.Store == nil || h.Store.db == nil {
		writeNotificationFailure(w, r, coreFailure(503, "notification_unavailable"))
		return true
	}
	status, value, err := h.Store.templateRequest(r, principal, strings.TrimPrefix(path, templateRoot))
	if err != nil {
		writeNotificationFailure(w, r, err)
	} else {
		writeManagementSuccess(w, r, status, value)
	}
	return true
}

func (s *Store) templateRequest(r *http.Request, p UserPrincipal, path string) (int, any, error) {
	bad := coreFailure(400, "invalid_request")
	missing := coreFailure(404, "resource_not_found")
	ctx := r.Context()
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	id := parts[0]
	if r.Method == "GET" {
		if path == "/variables" {
			return 200, map[string]any{
				"alarm":  map[string]any{"variables": []string{"subject", "text", "alarmId", "alarmKind"}, "sample": templateSample("alarm")},
				"direct": map[string]any{"variables": []string{"subject", "text"}, "sample": templateSample("direct")},
			}, nil
		}
		if path == "" || (len(parts) == 2 && parts[1] == "versions" && id != "") {
			q := r.URL.Query()
			channel := q.Get("channel")
			if len(q["channel"]) > 1 || (channel != "" && (id != "" || (channel != "email" && channel != "sms" && channel != "voice"))) {
				return 0, nil, bad
			}
			q.Del("channel")
			page, size, err := parseNotificationGroupPage(q)
			if err != nil {
				return 0, nil, bad
			}
			data, err := s.templatePage(ctx, p.TenantID, id, channel, page, size)
			return 200, data, err
		}
		if len(parts) == 1 {
			d, err := scanTemplate(s.db.QueryRowContext(ctx, "SELECT "+templateColumns+" FROM notification_templates WHERE tenant_id=$1 AND id=$2", p.TenantID, id))
			return 200, d, err
		}
		if len(parts) == 3 && parts[1] == "versions" {
			v, err := s.GetTemplateVersion(ctx, p.TenantID, parts[2])
			if err == nil && v.TemplateID != id {
				return 0, nil, missing
			}
			return 200, v, err
		}
		return 0, nil, missing
	}
	if r.Body == nil {
		return 0, nil, bad
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, (1<<20)+1))
	if err != nil || len(raw) > 1<<20 {
		return 0, nil, bad
	}
	action := ""
	status := 200
	switch {
	case r.Method == "POST" && path == "/preview":
		var in struct {
			TemplateContent
			Payload *contract.SourceEventPayload `json:"payload,omitempty"`
		}
		if contract.DecodeStrictJSON(raw, &in) != nil {
			return 0, nil, bad
		}
		sample := templateSample(in.EventType)
		if in.Payload != nil {
			sample = *in.Payload
		}
		title, text, err := (TemplateVersion{TemplateContent: in.TemplateContent}).Render(in.Channel, sample)
		return 200, map[string]any{"title": title, "text": text, "queued": 0}, err
	case r.Method == "POST" && path == "":
		action = "create"
		status = 201
	case r.Method == "PUT" && len(parts) == 1 && id != "":
		action = "edit"
	case r.Method == "POST" && len(parts) == 2 && id != "" && (parts[1] == "versions" || parts[1] == "archive"):
		action = parts[1]
		if action == "versions" {
			status = 201
		}
	default:
		return 0, nil, missing
	}
	if len(r.Header.Values("Idempotency-Key")) != 1 {
		return 0, nil, bad
	}
	data, err := s.writeTemplate(ctx, p, r.Header.Get("Idempotency-Key"), id, action, raw)
	return status, data, err
}
