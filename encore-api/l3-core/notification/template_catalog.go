package notification

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"

	"encore.app/l3-core/notification/contract"
)

type TemplateContent struct {
	EventType string           `json:"eventType"`
	Channel   contract.Channel `json:"channel"`
	Title     string           `json:"title"`
	Text      string           `json:"text"`
}
type TemplateVersion struct {
	TemplateContent
	Name              string `json:"name"`
	TemplateID        string `json:"templateId"`
	TemplateVersionID string `json:"templateVersionId"`
	Revision          int64  `json:"revision"`
	Version           int64  `json:"version"`
	State             string `json:"state"`
}
type templateDraft struct {
	TemplateContent
	ID       string `json:"id"`
	Name     string `json:"name"`
	Version  int64  `json:"version"`
	Revision int64  `json:"revision"`
	State    string `json:"state"`
}

// Sanitized AddAlarmInfo fixture. The bridge supplies alarmKind, not a telemetry map.
func templateSample(event string) contract.SourceEventPayload {
	if event == "direct" {
		return contract.SourceEventPayload{Subject: "自动化通知", Text: "巡检已完成", Variables: map[string]json.RawMessage{}}
	}
	return contract.SourceEventPayload{Subject: "[ALERT] N13-demo", Text: "[H] Alert: N13-demo\nLevel: H\nTime: 2026-12-18 14:12:27\nDescription: \nDetails: demo", Variables: map[string]json.RawMessage{"alarmId": json.RawMessage(`"demo"`), "alarmKind": json.RawMessage(`"history"`)}}
}

func (v TemplateVersion) Render(channel contract.Channel, p contract.SourceEventPayload) (string, string, error) {
	if channel != v.Channel || (channel != contract.ChannelEmail && channel != contract.ChannelSMS && channel != contract.ChannelVoice) {
		return "", "", coreFailure(422, "channel_mismatch")
	}
	if (v.EventType != "alarm" && v.EventType != "direct") || strings.TrimSpace(v.Text) == "" || (channel == contract.ChannelEmail && strings.TrimSpace(v.Title) == "") || ((channel == contract.ChannelSMS || channel == contract.ChannelVoice) && v.Title != "") {
		return "", "", coreFailure(400, "invalid_request")
	}
	// Use the existing grammar and lookup for both the permitted event fields and real payload.
	sample := templateSample(v.EventType)
	render := func(src string) (string, error) {
		if len(src) > 64<<10 {
			return "", coreFailure(422, "plan_limit_exceeded")
		}
		if !validNotificationTextTemplate(src) {
			return "", coreFailure(400, "invalid_request")
		}
		for _, match := range placeholder.FindAllStringSubmatch(src, -1) {
			key := match[1]
			if _, ok := notificationVariable(key, sample); !ok {
				return "", coreFailure(422, "missing_variable")
			}
			raw, ok := notificationVariable(key, p)
			if !ok || string(raw) == "null" || string(raw) == `""` {
				return "", coreFailure(422, "missing_variable")
			}
		}
		out, err := renderNotificationText(src, p)
		if err != nil {
			return "", coreFailure(422, "missing_variable")
		}
		return out, nil
	}
	title, err := render(v.Title)
	if err != nil {
		return "", "", err
	}
	text, err := render(v.Text)
	if err != nil {
		return "", "", err
	}
	return title, text, nil
}

type templateScanner interface{ Scan(...any) error }

func scanTemplate(row templateScanner) (templateDraft, error) {
	var d templateDraft
	err := row.Scan(&d.ID, &d.Name, &d.EventType, &d.Channel, &d.Title, &d.Text, &d.Version, &d.Revision, &d.State)
	if err == sql.ErrNoRows {
		return d, coreFailure(404, "resource_not_found")
	}
	return d, err
}

const templateColumns = "id,name,event_type,channel,title,body,version,revision,state"
const versionColumns = "id,template_id,name,event_type,channel,title,body,version,revision"

func scanTemplateVersion(row templateScanner) (TemplateVersion, error) {
	v := TemplateVersion{State: "published"}
	err := row.Scan(&v.TemplateVersionID, &v.TemplateID, &v.Name, &v.EventType, &v.Channel, &v.Title, &v.Text, &v.Version, &v.Revision)
	if err == sql.ErrNoRows {
		return TemplateVersion{}, coreFailure(404, "resource_not_found")
	}
	return v, err
}

// GetTemplateVersion never falls back to the draft, including after archive.
func (s *Store) GetTemplateVersion(ctx context.Context, tenantID, versionID string) (TemplateVersion, error) {
	return scanTemplateVersion(s.db.QueryRowContext(ctx, "SELECT "+versionColumns+" FROM notification_template_versions WHERE tenant_id=$1 AND id=$2", tenantID, versionID))
}
func (s *Store) templatePage(ctx context.Context, tenant, id, channel string, page, size int) (any, error) {
	versions := id != ""
	q := " FROM notification_templates WHERE tenant_id=$1 AND ($2='' OR channel=$2)"
	cols, order, arg := templateColumns, "updated_at DESC,id", channel
	if versions {
		if _, err := scanTemplate(s.db.QueryRowContext(ctx, "SELECT "+templateColumns+" FROM notification_templates WHERE tenant_id=$1 AND id=$2", tenant, id)); err != nil {
			return nil, err
		}
		q = " FROM notification_template_versions WHERE tenant_id=$1 AND template_id=$2"
		cols, order, arg = versionColumns, "revision DESC", id
	}
	var total int
	if err := s.db.QueryRowContext(ctx, "SELECT count(*)"+q, tenant, arg).Scan(&total); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, "SELECT "+cols+q+" ORDER BY "+order+" LIMIT $3 OFFSET $4", tenant, arg, size, (page-1)*size)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []any{}
	for rows.Next() {
		var item any
		if versions {
			item, err = scanTemplateVersion(rows)
		} else {
			item, err = scanTemplate(rows)
		}
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return map[string]any{"items": items, "total": total}, rows.Err()
}
