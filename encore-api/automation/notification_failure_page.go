package automation

import (
	"encore.app/l1-access/authn"

	"strings"
	"time"
)

type FailurePage struct {
	Offset int `query:"offset" json:"offset"`
}
type NotificationFailure struct {
	ID        string    `json:"id"`
	Source    string    `json:"source"`
	SourceID  string    `json:"source_id"`
	Reason    string    `json:"reason"`
	CreatedAt time.Time `json:"created_at"`
}
type NotificationFailures struct {
	Items []NotificationFailure `json:"items"`
	Total int                   `json:"total"`
}

func canReadFailures(d *authn.Data) bool {
	if d == nil || strings.TrimSpace(d.TenantID) == "" {
		return false
	}
	if len(d.Scopes) > 0 {
		for _, s := range d.Scopes {
			if s == "notification:read" || s == "*" {
				return true
			}
		}
		return false
	}
	for _, r := range d.Roles {
		switch strings.ToUpper(r) {
		case "TENANT_ADMIN", "TENANT_USER", "TENANT_VIEWER", "SYS_ADMIN", "PLATFORM_ADMIN":
			return true
		}
	}
	return false
}

func failureQuery(mysql bool) string {
	reason, ref, resolution := "payload->'outcome'->>'reason'", "payload->'outcome'->>'notification_id'", "payload->>'resolution_error'"
	if mysql {
		reason, ref, resolution = "JSON_UNQUOTE(JSON_EXTRACT(payload,'$.outcome.reason'))", "JSON_UNQUOTE(JSON_EXTRACT(payload,'$.outcome.notification_id'))", "JSON_UNQUOTE(JSON_EXTRACT(payload,'$.resolution_error'))"
	}
	// Project only safe identifiers and flags. Never expose provider errors or message bodies.
	return `SELECT id,created_at,coalesce(run_id,''),scope_key,
 state='resolution_failed' OR coalesce(` + resolution + `,'')<>'',
 coalesce(last_error,'')='notification owner not configured',count(*) over()
 FROM auto_outbox WHERE tenant_id=$1 AND kind='notification'
 AND state IN ('failed','resolution_failed','unresolved')
 AND coalesce(accepted_ref,'')='' AND coalesce(` + ref + `,'')=''
 AND coalesce(` + reason + `,'') NOT IN ('notification_blocked','provider_outcome_unknown','handed_off_to_notification_core')
 ORDER BY created_at DESC,id DESC LIMIT 10 OFFSET $2`
}

func (f *NotificationFailure) describe(run, scope string, resolution, missing bool) {
	f.Source, f.SourceID = "自动化", f.ID
	if run != "" {
		f.Source, f.SourceID = "场景执行", run
	} else if strings.HasPrefix(scope, "alarm:") {
		f.Source, f.SourceID = "告警", strings.TrimPrefix(scope, "alarm:")
	}
	f.Reason = "通知提交失败，请检查通知服务及策略配置"
	if resolution {
		f.Reason = "通知策略解析失败，请检查策略配置和自动化服务的读取权限"
	} else if missing {
		f.Reason = "自动化服务未配置通知服务"
	}
}
