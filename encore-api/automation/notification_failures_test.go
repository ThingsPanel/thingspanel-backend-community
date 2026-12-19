package automation

import (
	"encore.app/l1-access/authn"
	"strings"
	"testing"
)

func TestNotificationFailureAccess(t *testing.T) {
	d := &authn.Data{Roles: []string{"tenant_viewer"}}
	if canReadFailures(d) {
		t.Fatal("empty tenant")
	}
	d.TenantID = "A"
	if !canReadFailures(d) {
		t.Fatal("viewer")
	}
	d.Scopes = []string{"notification:send"}
	if canReadFailures(d) {
		t.Fatal("send only")
	}
}
func TestNotificationFailureProjection(t *testing.T) {
	for _, mysql := range []bool{true, false} {
		q := failureQuery(mysql)
		for _, part := range []string{"tenant_id=$1", "kind='notification'", "coalesce(accepted_ref,'')=''", "notification_id", "provider_outcome_unknown", "resolution_error", "unresolved"} {
			if !strings.Contains(q, part) {
				t.Fatal(part)
			}
		}
	}
	var f NotificationFailure
	f.describe("", "alarm:123", true, false)
	if f.SourceID != "123" || !strings.Contains(f.Reason, "策略解析失败") {
		t.Fatal(f)
	}
}
