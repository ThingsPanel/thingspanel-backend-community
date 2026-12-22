package notification

import (
	"context"
	"encoding/json"
	"testing"

	"encore.app/l3-core/notification/contract"
)

func TestDeliveryContactVisibility(t *testing.T) {
	ctx := context.Background()
	s := &Store{protector: newTestSnapshotProtector()}
	manager := UserPrincipal{TenantID: "a", UserID: "manager", Scopes: []string{"notification:read", "notification:manage"}}
	reader := UserPrincipal{TenantID: "a", UserID: "reader", Scopes: []string{"notification:read"}}
	other := manager
	other.TenantID = "b"
	const masked = "*****"
	for _, tc := range []struct {
		name                                string
		principal                           UserPrincipal
		id, kind, storedKind, address, want string
	}{
		{"email", manager, "d", "email", "email", "pond@example.test", "pond@example.test"},
		{"sms", manager, "d", "phone", "phone", "+8613800000000", "+8613800000000"},
		{"reader email", reader, "d", "email", "email", "pond@example.test", "pond@example.test"},
		{"reader phone", reader, "d", "phone", "phone", "+8613800000000", masked},
		{"without read", UserPrincipal{TenantID: "a", UserID: "user", Scopes: []string{"notification:manage"}}, "d", "email", "email", "pond@example.test", masked},
		{"other tenant", other, "d", "email", "email", "pond@example.test", masked},
		{"other delivery", manager, "another", "email", "email", "pond@example.test", masked},
		{"mismatched kind", manager, "d", "email", "webhook", "private-hook", masked},
		{"app token", manager, "d", "user_id", "user_id", "device-token", masked},
		{"webhook", manager, "d", "webhook", "webhook", "private-hook", masked},
		{"empty snapshot address", manager, "d", "email", "email", "", masked},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body, err := json.Marshal(contract.Recipient{Kind: tc.storedKind, Address: tc.address})
			if err != nil {
				t.Fatal(err)
			}
			snapshot, err := s.seal(ctx, SnapshotAAD{ScopeKind: "tenant", TenantID: "a", ResourceID: "d", Version: 1, Purpose: "delivery-recipient", Slot: "recipient"}, body)
			if err != nil {
				t.Fatal(err)
			}
			v := contract.DeliveryView{Recipient: contract.DeliveryRecipient{Kind: tc.kind, Display: masked}}
			v.DeliveryID = tc.id
			s.displayDeliveryContact(ctx, deliveryAccessFor(tc.principal), &v, snapshot)
			if v.Recipient.Display != tc.want {
				t.Fatal("unexpected recipient visibility")
			}
		})
	}
}

func TestLocalTraceQuery(t *testing.T) {
	db := openNotificationTestDB(t)
	db.SetMaxOpenConns(1)
	ctx := context.Background()
	_, err := db.Exec(`SET search_path=pg_temp;
CREATE TEMP TABLE notification_requests(tenant_id text,id text,source_type text,source_id text,intake_status text,blocked_reason text,created_at timestamptz default now(),source_deployment_id text,source_event_id text,action_id text,source_group_id text,group_id text,source_group_revision bigint,group_revision bigint,recipient_issues jsonb NOT NULL DEFAULT '[]'::jsonb);
CREATE TEMP TABLE notification_deliveries(tenant_id text,request_id text,id text,dispatch_status text,delivery_status text,attempt_count int,provider_message_id text,ordinal int,error_code text,simulated boolean);
INSERT INTO notification_requests VALUES ('a','r','alarm','e','ready',null,now(),'d','e','first','p',null,3,null,'[{"binding":1,"reason":"invalid_address"}]'),('a','s','alarm','e','blocked','missing',now(),'d','e','second','gone',null,2,null,DEFAULT);
INSERT INTO notification_deliveries VALUES ('a','r','one','accepted','delivered',2,'m',1,null,true),('a','r','two','failed','unknown',1,null,2,'UNDELIV',false),('b','r','foreign','accepted','pending',1,null,3,null,false)`)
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
				!v.Deliveries[0].Simulated || v.Deliveries[1].Simulated ||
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
