package notification

import (
	"context"
	"testing"
)

func TestLocalTraceQuery(t *testing.T) {
	db := openNotificationTestDB(t)
	db.SetMaxOpenConns(1)
	ctx := context.Background()
	_, err := db.Exec(`SET search_path=pg_temp;
CREATE TEMP TABLE notification_requests(tenant_id text,id text,source_type text,source_id text,intake_status text,blocked_reason text,created_at timestamptz default now(),source_deployment_id text,source_event_id text,action_id text,source_group_id text,group_id text,source_group_revision bigint,group_revision bigint,recipient_issues jsonb NOT NULL DEFAULT '[]'::jsonb);
CREATE TEMP TABLE notification_deliveries(tenant_id text,request_id text,id text,dispatch_status text,delivery_status text,attempt_count int,provider_message_id text,ordinal int,error_code text);
INSERT INTO notification_requests VALUES ('a','r','alarm','e','ready',null,now(),'d','e','first','p',null,3,null,'[{"binding":1,"reason":"invalid_address"}]'),('a','s','alarm','e','blocked','missing',now(),'d','e','second','gone',null,2,null,DEFAULT);
INSERT INTO notification_deliveries VALUES ('a','r','one','accepted','delivered',2,'m',1,null),('a','r','two','failed','unknown',1,null,2,'UNDELIV'),('b','r','foreign','accepted','pending',1,null,3,null)`)
	if err != nil {
		t.Fatal(err)
	}
	s := &Store{db: db}
	page, err := s.ListNotifications(ctx, "a", NotificationListFilter{Page: 1, PageSize: 10, SourceID: "e", SourceType: "alarm"})
	if err != nil || len(page.Items) != 2 {
		t.Fatal(err, page)
	}
	for _, v := range page.Items {
		if v.SourceDeploymentID != "d" || v.SourceEventID != "e" {
			t.Fatal(v)
		}
		switch v.ActionID {
		case "first":
			if len(v.RecipientIssues) != 1 || v.RecipientIssues[0].Binding != 1 || v.RecipientIssues[0].Reason != "invalid_address" {
				t.Fatal(v.RecipientIssues)
			}
			if v.PolicyRevision != 3 || v.PolicyID != "p" || len(v.Deliveries) != 2 || v.Deliveries[0].AttemptCount != 2 || v.Deliveries[1].DispatchStatus != "failed" ||
				v.Deliveries[0].Error != nil || v.Deliveries[1].Error == nil || v.Deliveries[1].Error.Code != "UNDELIV" {
				t.Fatal(v)
			}
		case "second":
			if len(v.RecipientIssues) != 0 || len(v.Deliveries) != 0 || v.BlockedReason != "missing" || v.PolicyID != "gone" {
				t.Fatal(v)
			}
		default:
			t.Fatal(v)
		}
	}
	if _, err := s.GetNotification(ctx, "b", "r"); err == nil {
		t.Fatal("cross tenant read")
	}
}
