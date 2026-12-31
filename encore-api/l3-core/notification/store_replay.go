package notification

import (
	"context"
	"database/sql"

	"encore.app/l3-core/notification/contract"
)

func (s *Store) FindManagementReplay(ctx context.Context, tenantID, operation, idempotencyKey, requestDigest string) (ManagementReplay, bool, error) {
	record, ok, err := idempotencyStore().FindManagementReplay(ctx, s.database, tenantID, operation, idempotencyKey, requestDigest)
	return ManagementReplay(record), ok, err
}
func (s *Store) FindGroupReplay(ctx context.Context, tenantID, groupID, operation, idempotencyKey, requestDigest string) (contract.GroupView, bool, error) {
	replay, ok, err := s.FindManagementReplay(ctx, tenantID, operation, idempotencyKey, requestDigest)
	if err != nil || !ok {
		return contract.GroupView{}, ok, err
	}
	if replay.ResourceType != "group" || replay.ResourceID != groupID {
		return contract.GroupView{}, false, storeErr(StoreErrorConflict)
	}
	view, err := s.getGroupVersion(ctx, tenantID, groupID, replay.Version)
	return view, err == nil, err
}

func (s *Store) FindInstanceReplay(ctx context.Context, tenantID, instanceID, operation, idempotencyKey, requestDigest string) (contract.InstanceView, bool, error) {
	replay, ok, err := s.FindManagementReplay(ctx, tenantID, operation, idempotencyKey, requestDigest)
	if err != nil || !ok {
		return contract.InstanceView{}, ok, err
	}
	if replay.ResourceType != "instance" || replay.ResourceID != instanceID {
		return contract.InstanceView{}, false, storeErr(StoreErrorConflict)
	}
	view, err := s.getInstanceVersion(ctx, tenantID, instanceID, replay.Version)
	return view, err == nil, err
}

func (s *Store) FindPluginRegistrationReplay(ctx context.Context, tenantID, idempotencyKey, requestDigest string) (contract.PluginView, bool, error) {
	replay, ok, err := s.FindManagementReplay(ctx, tenantID, "plugin.register", idempotencyKey, requestDigest)
	if err != nil || !ok {
		return contract.PluginView{}, ok, err
	}
	if replay.ResourceType != "plugin" {
		return contract.PluginView{}, false, storeErr(StoreErrorConflict)
	}
	view, err := s.getPluginVersion(ctx, tenantID, replay.ResourceID, replay.Version)
	return view, err == nil, err
}

func (s *Store) FindSubmissionReplay(ctx context.Context, tenantID, idempotencyKey, intentDigest string) (contract.AcceptedData, bool, error) {
	return s.findAcceptedReplay(ctx, tenantID, "submission", idempotencyKey, intentDigest, "", "", "")
}

func (s *Store) FindSourceReplay(ctx context.Context, tenantID, idempotencyKey, intentDigest, deploymentID, sourceEventID, actionID string) (contract.AcceptedData, bool, error) {
	if deploymentID == "" || sourceEventID == "" || actionID == "" {
		return contract.AcceptedData{}, false, storeErr(StoreErrorInvalid)
	}
	db, err := s.database()
	if err != nil {
		return contract.AcceptedData{}, false, err
	}
	var storedDigest, notificationID string
	err = db.QueryRowContext(ctx, `
		SELECT intent_digest, id FROM notification_requests
		WHERE tenant_id=$1 AND source_deployment_id=$2 AND source_event_id=$3 AND action_id=$4
	`, tenantID, deploymentID, sourceEventID, actionID).Scan(&storedDigest, &notificationID)
	if err != nil && err != sql.ErrNoRows {
		return contract.AcceptedData{}, false, classifyStoreError(err)
	}
	if err == nil {
		if storedDigest != intentDigest {
			return contract.AcceptedData{}, false, storeErr(StoreErrorConflict)
		}
		return s.acceptedForNotification(ctx, tenantID, notificationID)
	}
	return s.findAcceptedReplay(ctx, tenantID, "source", idempotencyKey, intentDigest, deploymentID, sourceEventID, actionID)
}

func (s *Store) acceptedForNotification(ctx context.Context, tenantID, notificationID string) (contract.AcceptedData, bool, error) {
	return s.notifications().AcceptedForNotification(ctx, tenantID, notificationID)
}

func (s *Store) findAcceptedReplay(ctx context.Context, tenantID, operation, idempotencyKey, intentDigest, deploymentID, sourceEventID, actionID string) (contract.AcceptedData, bool, error) {
	return s.notifications().FindAcceptedReplay(ctx, tenantID, operation, idempotencyKey, intentDigest, deploymentID, sourceEventID, actionID)
}
