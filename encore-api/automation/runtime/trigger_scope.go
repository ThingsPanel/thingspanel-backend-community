package runtime

import (
	"context"
	"errors"
	"slices"
	"sync"

	"encore.app/automation/domain"
	"encore.app/automation/store"
)

// TriggerScopeResult is shared by ingress, timers, simulation and the effective
// rule view. Nil means allowed. It intentionally never uses action Targets.
// Resolve the current native directory membership, rather than a binding cache:
// moving a device to another template must stop new triggers immediately.
func (r *Runtime) TriggerScopeResult(ctx context.Context, rule *store.Rule, deviceID string) *domain.Result {
	scope := rule.Definition.TriggerScope
	if scope == nil && (deviceID == "" || rule.ID == "") {
		return nil
	}
	blocked := func(code, message string) *domain.Result {
		return &domain.Result{Verdict: domain.VerdictUnknown, Reasons: []domain.Reason{{
			Code: code, Message: message, DeviceID: deviceID,
		}}}
	}
	if deviceID == "" {
		return blocked("trigger_scope_mismatch", "需要指定触发范围内的设备")
	}
	var detached []string
	// Explicit device targets remain valid even after their template is detached.
	if rule.ID != "" && (scope == nil || !slices.Contains(scope.DeviceIDs, deviceID)) {
		var err error
		detached, err = r.store.DetachedTemplates(ctx, rule.TenantID, rule.ID, deviceID)
		if err != nil {
			return blocked("trigger_scope_unavailable", "无法确认模板引用状态")
		}
	}
	if scope == nil && len(detached) == 0 {
		return nil
	}
	if r.dir == nil {
		return blocked("trigger_scope_unavailable", "设备目录不可用，无法确认触发范围")
	}
	devices, err := r.dir.ByIDs(ctx, rule.TenantID, []string{deviceID})
	if err != nil {
		return blocked("trigger_scope_unavailable", "设备目录暂时不可用，无法确认触发范围")
	}
	for _, device := range devices {
		if device.ID == deviceID && device.TenantID == rule.TenantID && scope.Matches(deviceID, device.DeviceConfigID) {
			if slices.Contains(detached, device.DeviceConfigID) {
				return blocked("template_detached", "当前模板已解除引用")
			}
			return nil
		}
	}
	return blocked("trigger_scope_mismatch", "设备不在规则的触发范围内")
}

func (r *Runtime) selfTemplateLookup(ctx context.Context, tenantID, deviceID string) func() (string, error) {
	return sync.OnceValues(func() (string, error) {
		if r.dir == nil {
			return "", errors.New("device directory unavailable")
		}
		devices, err := r.dir.ByIDs(ctx, tenantID, []string{deviceID})
		if err != nil {
			return "", err
		}
		for _, device := range devices {
			if device.TenantID == tenantID && device.ID == deviceID {
				return device.DeviceConfigID, nil
			}
		}
		return "", errors.New("device unavailable")
	})
}
