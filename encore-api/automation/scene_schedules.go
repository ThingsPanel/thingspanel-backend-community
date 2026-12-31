package automation

import (
	"context"
	"database/sql"
	"errors"

	"encore.app/automation/runtime"
	"encore.app/automation/store"
	"encore.app/internal/authz"
	"encore.app/l1-access/authn"
	"encore.dev/beta/errs"
	scene "github.com/ThingsPanel/thingspanel-common-components/pkg/sceneautomation"
)

func scheduleError(err error) error {
	switch {
	case errors.Is(err, scene.ErrScheduleDenied):
		return &errs.Error{Code: errs.PermissionDenied, Message: "无权访问场景计划"}
	case errors.Is(err, scene.ErrInvalidSchedule):
		return &errs.Error{Code: errs.InvalidArgument, Message: err.Error()}
	default:
		return &errs.Error{Code: errs.Internal, Message: "计划事务未确认，请重新查询"}
	}
}

func scheduleTenantAccess(tenant, right string) bool {
	identity := authn.CurrentData()
	return identity != nil && sceneManager(tenant) && len(identity.AuthorizedDeviceIDs) == 0 && authz.Can(identity, "device", right)
}

func scheduleAccess(rt *runtime.Runtime, retiring bool) scene.ScheduleAccess {
	return func(ctx context.Context, tx *sql.Tx, tenant, rule string, action scene.ScheduleAction) (bool, error) {
		identity := authn.CurrentData()
		if identity == nil || !sceneManager(tenant) {
			return false, nil
		}
		right := "read"
		if action == scene.EditSchedules {
			right = "control"
		}
		// A tenant-wide manager must still be able to inspect or retire a
		// schedule after a target has disappeared. Never grant this exception
		// to a device-restricted principal, or when starting or editing work.
		if retiring || action == scene.ReadSchedules || rt.Store().MySQL {
			if scheduleTenantAccess(tenant, right) {
				return true, nil
			}
			if rt.Store().MySQL {
				return false, nil
			}
		}
		return rt.CheckScheduleTargets(ctx, tx, tenant, rule, scheduleTenantAccess(tenant, right), func(device string) bool {
			return authz.CanDevice(identity, right, device)
		})
	}
}

func authorizedSchedule(ctx context.Context, rt *runtime.Runtime, tenant, id string, action scene.ScheduleAction, retiring bool) (*store.Schedule, error) {
	if !sceneManager(tenant) {
		return nil, scheduleError(scene.ErrScheduleDenied)
	}
	s, err := rt.Store().GetSchedule(ctx, tenant, id)
	if err != nil {
		return nil, internal(err)
	}
	err = rt.Store().WithTx(ctx, func(tx *sql.Tx) error {
		ok, err := scheduleAccess(rt, retiring)(ctx, tx, tenant, s.RuleID, action)
		if err != nil {
			return err
		}
		if !ok {
			return scene.ErrScheduleDenied
		}
		return nil
	})
	if err != nil {
		return nil, scheduleError(err)
	}
	return s, nil
}

func nativeSchedule(s scene.ScheduleResponse) ScheduleResponse {
	return ScheduleResponse{ID: s.ID, TenantID: s.TenantID, RuleID: s.RuleID, Kind: string(s.Kind), Cron: s.Cron, Timezone: s.Timezone, RunAt: s.RunAt,
		MisfirePolicy: string(s.MisfirePolicy), Enabled: s.Enabled, NextFireAt: s.NextFireAt, LastFireAt: s.LastFireAt, CreatedAt: s.CreatedAt}
}

func scheduleInput(req *ScheduleRequest) scene.ScheduleRequest {
	spec := specFromRequest(req.Kind, req.Cron, req.Timezone, req.RunAt, req.MisfirePolicy)
	return scene.ScheduleRequest{RuleID: req.RuleID, Kind: scene.ScheduleKind(spec.Kind), Cron: spec.Cron,
		Timezone: spec.Timezone, RunAt: req.RunAt, MisfirePolicy: scene.MisfirePolicy(spec.Misfire), Enabled: req.Enabled}
}

func reviseSchedule(ctx context.Context, rt *runtime.Runtime, tenant, id string, req *scene.ScheduleRequest) (*ScheduleResponse, error) {
	if !sceneManager(tenant) {
		return nil, scheduleError(scene.ErrScheduleDenied)
	}
	sc, err := rt.Store().ReviseSchedule(ctx, tenant, id, req, false, scheduleAccess(rt, false))
	if err != nil {
		return nil, scheduleError(err)
	}
	out := scheduleResponse(sc)
	return &out, nil
}

func readSchedules(ctx context.Context, rt *runtime.Runtime, tenant, rule string, limit int) (*ListSchedulesResponse, error) {
	var rows []scene.ScheduleResponse
	err := rt.Store().WithTx(ctx, func(tx *sql.Tx) error {
		var err error
		rows, err = scene.ListSchedulesTx(ctx, tx, tenant, rule, limit, scheduleAccess(rt, false))
		return err
	})
	if err != nil {
		return nil, scheduleError(err)
	}
	out := &ListSchedulesResponse{Schedules: make([]ScheduleResponse, 0, len(rows))}
	for _, row := range rows {
		out.Schedules = append(out.Schedules, nativeSchedule(row))
	}
	return out, nil
}

func writeSchedule(ctx context.Context, rt *runtime.Runtime, tenant, stopID string, req scene.ScheduleRequest) (*ScheduleResponse, error) {
	var row scene.ScheduleResponse
	err := rt.Store().WithTx(ctx, func(tx *sql.Tx) error {
		var err error
		if stopID == "" {
			row, err = scene.CreateScheduleTx(ctx, tx, tenant, req, scheduleAccess(rt, false))
			return err
		}
		row, err = scene.StopScheduleTx(ctx, tx, tenant, stopID, scheduleAccess(rt, true))
		if err != nil {
			return err
		}
		return store.CancelScheduleFiresTx(ctx, tx, tenant, row.ID, row.RuleID)
	})
	if err != nil {
		return nil, scheduleError(err)
	}
	out := nativeSchedule(row)
	return &out, nil
}
