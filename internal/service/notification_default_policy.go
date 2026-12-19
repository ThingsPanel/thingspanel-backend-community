package service

import (
	"context"
	"errors"

	"project/internal/dal"
)

var (
	ErrDefaultPolicyInvalid     = errors.New("notification default policy request invalid")
	ErrDefaultPolicyConflict    = errors.New("notification default policy version conflict")
	ErrDefaultPolicyUnavailable = errors.New("notification default policy unavailable")
)

type DefaultPolicySummary struct {
	EventType     string `json:"eventType,omitempty"`
	NativeGroupID string `json:"nativeGroupId"`
	AliasGroupID  string `json:"aliasGroupId"`
	Name          string `json:"name"`
	GroupRevision int64  `json:"groupRevision"`
	RouteVersion  int64  `json:"routeVersion"`
	Status        string `json:"status"`
	Ready         bool   `json:"ready"`
}

type TenantDefaultPolicyView struct {
	Version           int64                  `json:"version"`
	Selected          *DefaultPolicySummary  `json:"selected"`
	AvailablePolicies []DefaultPolicySummary `json:"availablePolicies"`
}

// GetAutomationNotificationPolicies binds a private reader request to the same
// deployment that owns the community policy routes.
func GetAutomationNotificationPolicies(ctx context.Context, deploymentID, tenantID string) (TenantDefaultPolicyView, error) {
	bridge := currentSourceBridge()
	if bridge == nil || !bridge.Enabled() || bridge.DeploymentID() != deploymentID {
		return TenantDefaultPolicyView{}, ErrDefaultPolicyUnavailable
	}
	return GetTenantDefaultPolicy(ctx, tenantID)
}

func GetTenantDefaultPolicy(ctx context.Context, tenantID string) (TenantDefaultPolicyView, error) {
	var view TenantDefaultPolicyView
	bridge := currentSourceBridge()
	if bridge == nil || !bridge.Enabled() || tenantID == "" {
		return view, ErrDefaultPolicyUnavailable
	}
	selected, available, err := dal.GetTenantDefaultPolicy(ctx, bridge.DeploymentID(), tenantID)
	if err != nil {
		return view, ErrDefaultPolicyUnavailable
	}
	view.Version = selected.Version
	view.AvailablePolicies = make([]DefaultPolicySummary, 0, len(available))
	for _, state := range available {
		summary := checkedPolicySummary(ctx, bridge, tenantID, state)
		if summary.Ready {
			view.AvailablePolicies = append(view.AvailablePolicies, summary)
		}
	}
	if selected.NativeGroupID != nil && selected.AliasGroupID != nil {
		nativeID, aliasID := *selected.NativeGroupID, *selected.AliasGroupID
		key := dal.SourceRouteKey{DeploymentID: bridge.DeploymentID(), TenantID: tenantID, LegacyGroup: aliasID}
		state, stateErr := dal.GetNativePublishState(ctx, key, nativeID)
		if stateErr != nil {
			state = dal.NativePublishState{NativeGroupID: nativeID, LegacyGroupID: aliasID, GroupRevision: selected.GroupRevision, Status: "unavailable", Engine: "legacy"}
		}
		summary := checkedPolicySummary(ctx, bridge, tenantID, state)
		if summary.EventType == "direct" {
			summary.Ready = false
			summary.Status = "unavailable"
		}
		view.Selected = &summary
	}
	return view, nil
}

func SetTenantDefaultPolicy(ctx context.Context, tenantID, nativeGroupID string, expectedVersion int64) (TenantDefaultPolicyView, error) {
	var view TenantDefaultPolicyView
	bridge := currentSourceBridge()
	if bridge == nil || !bridge.Enabled() || tenantID == "" || expectedVersion < 0 || !validNativeGroupIDOrEmpty(nativeGroupID) {
		return view, ErrDefaultPolicyInvalid
	}
	aliasID := ""
	var checkedRevision int64
	if nativeGroupID != "" {
		aliasID = deterministicNativeAliasID(bridge.DeploymentID(), tenantID, nativeGroupID)
		key := dal.SourceRouteKey{DeploymentID: bridge.DeploymentID(), TenantID: tenantID, LegacyGroup: aliasID}
		state, err := dal.GetNativePublishState(ctx, key, nativeGroupID)
		if err != nil {
			return view, ErrDefaultPolicyUnavailable
		}
		summary := checkedPolicySummary(ctx, bridge, tenantID, state)
		if !summary.Ready || summary.EventType == "direct" {
			return view, ErrDefaultPolicyInvalid
		}
		checkedRevision = summary.GroupRevision
	}
	if _, err := dal.SetCheckedTenantDefaultPolicy(ctx, bridge.DeploymentID(), tenantID, nativeGroupID, aliasID, expectedVersion, checkedRevision); err != nil {
		switch {
		case errors.Is(err, dal.ErrDefaultPolicyConflict):
			return view, ErrDefaultPolicyConflict
		case errors.Is(err, dal.ErrDefaultPolicyInvalid):
			return view, ErrDefaultPolicyInvalid
		default:
			return view, ErrDefaultPolicyUnavailable
		}
	}
	return GetTenantDefaultPolicy(ctx, tenantID)
}

// Reuse the verified tenant and revision snapshot; never make a second
// lookup of the current template version to decide eligibility.
func checkedPolicySummary(ctx context.Context, bridge *SourceBridge, tenantID string, state dal.NativePublishState) DefaultPolicySummary {
	summary := summaryFromNativeState(state)
	if !summary.Ready {
		return summary
	}
	if bridge == nil || !bridge.Enabled() || tenantID == "" || state.LegacyGroupID == "" || state.NativeGroupID == "" || state.GroupRevision < 1 {
		summary.Ready = false
		summary.Status = "unavailable"
		return summary
	}
	eventType, err := bridge.nativePublishPurpose(ctx, SourceGroupProjectionRequest{
		SourceDeploymentID: bridge.DeploymentID(), TenantID: tenantID, LegacyGroupID: state.LegacyGroupID, NotificationGroupID: state.NativeGroupID, GroupRevision: state.GroupRevision,
	})
	if err != nil {
		summary.Status = "unavailable"
		summary.Ready = false
	} else {
		summary.EventType = eventType
	}
	return summary
}

func summaryFromNativeState(state dal.NativePublishState) DefaultPolicySummary {
	return DefaultPolicySummary{NativeGroupID: state.NativeGroupID, AliasGroupID: state.LegacyGroupID, Name: state.Name,
		GroupRevision: state.GroupRevision, RouteVersion: state.RouteVersion, Status: state.Status, Ready: state.Published && state.Enabled && state.Engine == "encore"}
}

func validNativeGroupIDOrEmpty(value string) bool {
	if value == "" {
		return true
	}
	return validNativeGroupID(value)
}
