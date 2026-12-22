package notification

import (
	"context"
	"database/sql"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"encore.app/l3-core/notification/contract"
)

func (s *Store) GetNotification(ctx context.Context, tenantID, notificationID string) (contract.NotificationView, error) {
	db, err := s.database()
	if err != nil {
		return contract.NotificationView{}, err
	}
	var view contract.NotificationView
	var issues []byte
	var created time.Time
	err = db.QueryRowContext(ctx, `SELECT id,source_type,source_id,intake_status,COALESCE(blocked_reason,''),created_at,COALESCE(source_deployment_id,''),COALESCE(source_event_id,''),COALESCE(action_id,''),COALESCE(source_group_id,group_id,''),COALESCE(source_group_revision,group_revision,0),recipient_issues FROM notification_requests WHERE tenant_id=$1 AND id=$2`, tenantID, notificationID).Scan(&view.ID, &view.Source.Type, &view.Source.ID, &view.IntakeStatus, &view.BlockedReason, &created, &view.SourceDeploymentID, &view.SourceEventID, &view.ActionID, &view.PolicyID, &view.PolicyRevision, &issues)
	if err != nil {
		return contract.NotificationView{}, classifyStoreError(err)
	}
	if err := json.Unmarshal(issues, &view.RecipientIssues); err != nil {
		return contract.NotificationView{}, storeErr(StoreErrorUnavailable)
	}
	view.CreatedAt = created.UTC().Format(time.RFC3339Nano)
	rows, err := db.QueryContext(ctx, `SELECT id,dispatch_status,delivery_status,attempt_count,COALESCE(provider_message_id,''),COALESCE(error_code,''),simulated FROM notification_deliveries WHERE tenant_id=$1 AND request_id=$2 ORDER BY ordinal`, tenantID, notificationID)
	if err != nil {
		return contract.NotificationView{}, classifyStoreError(err)
	}
	defer rows.Close()
	for rows.Next() {
		var d contract.DeliverySummary
		var code string
		if err := rows.Scan(&d.DeliveryID, &d.DispatchStatus, &d.DeliveryStatus, &d.AttemptCount, &d.ProviderMessageID, &code, &d.Simulated); err != nil {
			return contract.NotificationView{}, classifyStoreError(err)
		}
		if code != "" {
			d.Error = &contract.RedactedError{Code: code, Message: "delivery failed"}
		}
		view.Deliveries = append(view.Deliveries, d)
	}
	if err := rows.Err(); err != nil {
		return contract.NotificationView{}, classifyStoreError(err)
	}
	if view.Deliveries == nil {
		view.Deliveries = []contract.DeliverySummary{}
	}
	return view, nil
}

func (s *Store) GetDelivery(ctx context.Context, tenantID, deliveryID string) (contract.DeliveryView, error) {
	return s.getDelivery(ctx, deliveryAccess{tenant: tenantID}, deliveryID)
}

// Tenant readers can see email destinations. Phone numbers require management access.
// Internal queries that have just a tenant ID retain the redacted projection.
type deliveryAccess struct {
	tenant string
	email  bool
	phone  bool
}

func deliveryAccessFor(p UserPrincipal) deliveryAccess {
	read := requireNotificationScope(p, "notification:read") == nil
	return deliveryAccess{tenant: p.TenantID, email: read, phone: read && requireNotificationScope(p, "notification:manage") == nil}
}

func (a deliveryAccess) selectSQL() string {
	q := `SELECT d.id,d.dispatch_status,d.delivery_status,d.attempt_count,COALESCE(d.provider_message_id,''),
		r.id,d.instance_id,d.config_version,d.recipient_kind,d.recipient_display,r.source_type,r.source_id,
		d.created_at,d.error_code,d.simulated`
	if a.email || a.phone {
		q += ",d.recipient_key_ref,d.recipient_ciphertext,d.recipient_aad_version"
	}
	return q + ` FROM notification_deliveries d JOIN notification_requests r ON r.tenant_id=d.tenant_id AND r.id=d.request_id WHERE `
}

func (s *Store) getDelivery(ctx context.Context, access deliveryAccess, deliveryID string) (contract.DeliveryView, error) {
	db, err := s.database()
	if err != nil {
		return contract.DeliveryView{}, err
	}
	row := db.QueryRowContext(ctx, access.selectSQL()+"d.tenant_id=$1 AND d.id=$2", access.tenant, deliveryID)
	return s.scanDelivery(ctx, access, row)
}

func (s *Store) scanDelivery(ctx context.Context, access deliveryAccess, row interface{ Scan(...any) error }) (contract.DeliveryView, error) {
	var v contract.DeliveryView
	var created time.Time
	var errorCode sql.NullString
	var snapshot ProtectedSnapshot
	fields := []any{&v.DeliveryID, &v.DispatchStatus, &v.DeliveryStatus, &v.AttemptCount, &v.ProviderMessageID,
		&v.NotificationID, &v.InstanceID, &v.ConfigVersion, &v.Recipient.Kind, &v.Recipient.Display,
		&v.Source.Type, &v.Source.ID, &created, &errorCode, &v.Simulated}
	if access.email || access.phone {
		fields = append(fields, &snapshot.KeyRef, &snapshot.Ciphertext, &snapshot.AADVersion)
	}
	if err := row.Scan(fields...); err != nil {
		return contract.DeliveryView{}, classifyStoreError(err)
	}
	v.CreatedAt = created.UTC().Format(time.RFC3339Nano)
	if errorCode.Valid {
		v.Error = &contract.RedactedError{Code: errorCode.String, Message: "delivery failed"}
	}
	s.displayDeliveryContact(ctx, access, &v, snapshot)
	return v, nil
}

func (s *Store) displayDeliveryContact(ctx context.Context, access deliveryAccess, v *contract.DeliveryView, snapshot ProtectedSnapshot) {
	if !(access.email && v.Recipient.Kind == "email" || access.phone && v.Recipient.Kind == "phone") {
		return
	}
	// A missing or unreadable snapshot leaves the stored display intact. Never
	// substitute the contact's current address for the historical destination.
	raw, err := s.open(ctx, SnapshotAAD{
		ScopeKind: "tenant", TenantID: access.tenant, ResourceID: v.DeliveryID,
		Version: 1, Purpose: "delivery-recipient", Slot: "recipient",
	}, snapshot)
	var recipient contract.Recipient
	if err == nil && json.Unmarshal(raw, &recipient) == nil && recipient.Kind == v.Recipient.Kind && recipient.Address != "" {
		v.Recipient.Display = recipient.Address
	}
}

func (s *Store) ListDeliveries(ctx context.Context, tenantID string, filter DeliveryFilter) (DeliveryPage, error) {
	return s.listDeliveries(ctx, deliveryAccess{tenant: tenantID}, filter)
}

func (s *Store) listDeliveries(ctx context.Context, access deliveryAccess, filter DeliveryFilter) (DeliveryPage, error) {
	tenantID := access.tenant
	if tenantID == "" || filter.Page < 1 || filter.PageSize < 1 || filter.PageSize > 200 {
		return DeliveryPage{}, storeErr(StoreErrorInvalid)
	}
	db, err := s.database()
	if err != nil {
		return DeliveryPage{}, err
	}
	where := []string{"d.tenant_id=$1"}
	args := []any{tenantID}
	add := func(expr string, value any) {
		args = append(args, value)
		where = append(where, strings.ReplaceAll(expr, "?", "$"+strconv.Itoa(len(args))))
	}
	if filter.InstanceID != "" {
		add("d.instance_id=?", filter.InstanceID)
	}
	if filter.SourceType != "" {
		add("r.source_type=?", filter.SourceType)
	}
	if filter.SourceID != "" {
		add("r.source_id=?", filter.SourceID)
	}
	if filter.DispatchStatus != "" {
		add("d.dispatch_status=?", string(filter.DispatchStatus))
	}
	if filter.DeliveryStatus != "" {
		add("d.delivery_status=?", string(filter.DeliveryStatus))
	}
	if filter.From != nil {
		add("d.created_at>=?", *filter.From)
	}
	if filter.To != nil {
		add("d.created_at<?", *filter.To)
	}
	clause := strings.Join(where, " AND ")
	var total int64
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM notification_deliveries d JOIN notification_requests r ON r.tenant_id=d.tenant_id AND r.id=d.request_id WHERE "+clause, args...).Scan(&total); err != nil {
		return DeliveryPage{}, classifyStoreError(err)
	}
	pageArgs := append(append([]any(nil), args...), filter.PageSize, (filter.Page-1)*filter.PageSize)
	limitPos := len(args) + 1
	offsetPos := len(args) + 2
	query := access.selectSQL() + clause + " ORDER BY d.created_at DESC,d.id LIMIT $" + itoa(limitPos) + " OFFSET $" + itoa(offsetPos)
	rows, err := db.QueryContext(ctx, query, pageArgs...)
	if err != nil {
		return DeliveryPage{}, classifyStoreError(err)
	}
	defer rows.Close()
	items := []contract.DeliveryView{}
	for rows.Next() {
		v, err := s.scanDelivery(ctx, access, rows)
		if err != nil {
			return DeliveryPage{}, err
		}
		items = append(items, v)
	}
	if err := rows.Err(); err != nil {
		return DeliveryPage{}, classifyStoreError(err)
	}
	return DeliveryPage{Items: items, Page: filter.Page, PageSize: filter.PageSize, Total: total}, nil
}

func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for value > 0 {
		i--
		buf[i] = byte('0' + value%10)
		value /= 10
	}
	return string(buf[i:])
}
