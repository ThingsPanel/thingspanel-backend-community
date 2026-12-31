package automation

import (
	"context"
	"database/sql"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"encore.app/automation/domain"
	"encore.app/internal/authz"
	"encore.app/l1-access/authn"
	"encore.dev/beta/errs"
	alarms "github.com/ThingsPanel/thingspanel-common-components/pkg/alarmnotification"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

// Use a distinct, view-only identity. Never fall back to automation's own connection.
var alarmReceiptReader = sync.OnceValues(func() (*sql.DB, string) {
	dsn := strings.TrimSpace(os.Getenv("TP_AUTOMATION_NOTIFICATION_RECEIPT_DSN"))
	deployment := strings.TrimSpace(os.Getenv("TP_SOURCE_DEPLOYMENT_ID"))
	if dsn == "" || deployment == "" {
		return nil, ""
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil || cfg.User == "" || cfg.User == "postgres" {
		return nil, ""
	}
	cfg.ConnectTimeout = 2 * time.Second
	cfg.RuntimeParams["default_transaction_read_only"] = "on"
	cfg.RuntimeParams["statement_timeout"] = "2000"
	pool := stdlib.OpenDB(*cfg)
	pool.SetMaxOpenConns(3)
	pool.SetMaxIdleConns(1)
	pool.SetConnMaxIdleTime(time.Minute)
	return pool, deployment
})

type AlarmReceiptResponse struct {
	TenantID       string                 `json:"tenantId"`
	SourceEventID  string                 `json:"sourceEventId"`
	ActionID       string                 `json:"actionId"`
	NotificationID string                 `json:"notificationId"`
	IntakeStatus   string                 `json:"intakeStatus"`
	Deliveries     []AlarmReceiptDelivery `json:"deliveries"`
}
type AlarmReceiptDelivery struct {
	DeliveryID     string `json:"deliveryId"`
	DispatchStatus string `json:"dispatchStatus"`
	DeliveryStatus string `json:"deliveryStatus"`
	Simulated      bool   `json:"simulated"`
}

func alarmReceiptAllowed(d *authn.Data) bool {
	return d != nil && strings.TrimSpace(d.UserID) != "" && slices.Contains(d.Roles, "TENANT_ADMIN") &&
		!slices.Contains(d.Roles, "SYS_ADMIN") && !slices.Contains(d.Roles, "PLATFORM_ADMIN") &&
		!slices.Contains(d.Roles, "platform_admin") && strings.TrimSpace(d.TenantID) != "" &&
		(len(d.Scopes) == 0 || slices.Contains(d.Scopes, "notification:read") || slices.Contains(d.Scopes, "*")) &&
		authz.Can(d, "device", "read")
}

// GetAlarmReceipt verifies immutable notification evidence. This endpoint never dispatches.
//
//encore:api auth method=GET path=/v1/alarms/:id/transitions/:transitionId/receipt
func (s *Service) GetAlarmReceipt(ctx context.Context, id, transitionId string) (*AlarmReceiptResponse, error) {
	tenant, err := mustTenant()
	if err != nil {
		return nil, err
	}
	caller := authn.CurrentData()
	denied := &errs.Error{Code: errs.PermissionDenied, Message: "alarm receipt access denied"}
	if !alarmReceiptAllowed(caller) {
		return nil, denied
	}
	user := caller.UserID
	missing := &errs.Error{Code: errs.NotFound, Message: "alarm receipt not verified"}
	unavailable := &errs.Error{Code: errs.Unavailable, Message: "alarm receipt unavailable"}
	if id == "" || transitionId == "" || len(id) > 128 || len(transitionId) > 128 {
		return nil, missing
	}
	rt, err := s.rtOrErr()
	if err != nil {
		return nil, unavailable
	}
	st := rt.Store()
	reader, deployment := alarmReceiptReader()
	if reader == nil || st.MySQL {
		return nil, unavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	ep, err := st.GetEpisodeByID(ctx, tenant, id)
	if err != nil || ep.TenantID != tenant || ep.SubjectID == "" || ep.PolicyID == "" {
		return nil, missing
	}
	authorize := func(ctx context.Context, k alarms.ReceiptKey) (bool, error) {
		d := authn.CurrentData()
		if !alarmReceiptAllowed(d) || d.UserID != user || d.TenantID != tenant || k.TenantID != tenant || k.DeploymentID != deployment || !authz.CanDevice(d, "read", ep.SubjectID) {
			return false, nil
		}
		rule, err := st.GetRule(ctx, tenant, ep.PolicyID)
		if err != nil || rule.Kind != domain.KindAlarm {
			return false, nil
		}
		devices, err := (nativeDirectory{}).ByIDs(ctx, tenant, []string{ep.SubjectID})
		return err == nil && len(devices) == 1 && devices[0].ID == ep.SubjectID && devices[0].TenantID == tenant, nil
	}
	link, err := alarms.LoadNativeLink(ctx, st.DB, tenant, deployment, id, transitionId, ep.SubjectID, ep.PolicyID, authorize)
	if err != nil || link == nil {
		return nil, missing
	}
	r, err := alarms.LookupNativeReceipt(ctx, reader, link.Key, authorize)
	if err != nil || r == nil {
		return nil, missing
	}
	out := &AlarmReceiptResponse{TenantID: r.TenantID, SourceEventID: r.SourceEventID, ActionID: r.ActionID, NotificationID: r.NotificationID, IntakeStatus: r.IntakeStatus, Deliveries: make([]AlarmReceiptDelivery, 0, len(r.Deliveries))}
	for _, d := range r.Deliveries {
		out.Deliveries = append(out.Deliveries, AlarmReceiptDelivery(d))
	}
	return out, nil
}
