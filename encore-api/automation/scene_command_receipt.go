package automation

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"encore.app/automation/domain"
	"encore.app/automation/ports"
	"encore.app/automation/store"
	"encore.app/internal/authz"
	"encore.app/l1-access/authn"
	"encore.dev/beta/errs"
	scene "github.com/ThingsPanel/thingspanel-common-components/pkg/sceneautomation"
)

func sceneManager(tenantID string) bool {
	d := authn.CurrentData()
	return d != nil && !d.Delegated && strings.TrimSpace(d.UserID) != "" && strings.TrimSpace(tenantID) != "" &&
		d.TenantID == tenantID && slices.Contains(d.Roles, "TENANT_ADMIN") && !slices.Contains(d.Roles, "SYS_ADMIN")
}

// SceneCommandReceipt exposes neither command arguments nor broker references.
type SceneCommandReceipt struct {
	Tenant   string `json:"tenant"`
	Rule     string `json:"rule"`
	Run      string `json:"run"`
	OutboxID string `json:"outboxId"`
	DeviceID string `json:"deviceId"`
	State    string `json:"state"`
}

// GetSceneCommandReceipt verifies one command from a persisted scene run. Never dispatch from a read.
//
//encore:api auth method=GET path=/v1/runs/:runId/commands/:outboxId/receipt
func (s *Service) GetSceneCommandReceipt(ctx context.Context, runId string, outboxId string) (*SceneCommandReceipt, error) {
	tenant, err := mustTenant()
	if err != nil {
		return nil, err
	}
	if !sceneManager(tenant) {
		return nil, &errs.Error{Code: errs.PermissionDenied, Message: "scene access denied"}
	}
	missing := &errs.Error{Code: errs.NotFound, Message: "scene command not found"}
	if runId == "" || outboxId == "" || len(runId) > 128 || len(outboxId) > 128 {
		return nil, missing
	}
	rt, err := s.rtOrErr()
	if err != nil {
		return nil, err
	}
	st := rt.Store()
	unavailable := &errs.Error{Code: errs.Unavailable, Message: "scene command evidence unavailable"}
	if st.MySQL {
		return nil, unavailable
	}

	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	user := authn.CurrentData().UserID
	// Only the authenticated tenant and persisted run identify the rule.
	// VerifyCommand also binds the actual outbox, action step and selected target.
	run, err := st.GetRun(ctx, tenant, runId)
	if errors.Is(err, store.ErrNotFound) {
		return nil, missing
	}
	if err != nil {
		return nil, unavailable
	}
	loc := scene.CommandLocator{TenantID: tenant, RuleID: run.RuleID, RunID: run.ID, OutboxID: outboxId}
	canRead := func(ctx context.Context, l scene.CommandLocator) (bool, error) {
		if l != loc || !sceneManager(tenant) || authn.CurrentData().UserID != user {
			return false, nil
		}
		ok, err := sceneHistory(ctx, st, tenant, l.RuleID)
		return ok && err == nil, nil
	}
	read := func(ctx context.Context, req scene.CommandRequest, ref string) (string, string, error) {
		id, state, err := lookupDeviceCommand(ctx, ports.CommandRequest{
			TenantID: req.TenantID, DeviceID: req.DeviceID, Kind: ports.CommandKind(req.Kind),
			Identifier: req.Identifier, Value: req.Value, IdempotencyKey: req.IdempotencyKey,
			ScopeKey: req.ScopeKey, Generation: req.Generation,
		}, ref)
		if err != nil {
			return "", "", scene.ErrCommandDenied
		}
		return id, state, nil
	}
	proof, err := scene.VerifyCommand(ctx, st.DB, loc, canRead, read)
	if errors.Is(err, scene.ErrCommandDenied) {
		return nil, missing
	}
	if err != nil {
		return nil, unavailable
	}
	return &SceneCommandReceipt{Tenant: proof.TenantID, Rule: proof.RuleID, Run: proof.RunID, OutboxID: proof.OutboxID, DeviceID: proof.DeviceID, State: proof.State}, nil
}

// Only the scene history readers need a redacted projection. Other native
// owners keep their own response shape and access control.
func sceneHistory(ctx context.Context, st *store.Store, tenant, ruleID string) (bool, error) {
	rule, err := st.GetRule(ctx, tenant, ruleID)
	if err != nil {
		return false, &errs.Error{Code: errs.NotFound, Message: "rule unavailable"}
	}
	if rule.Kind != domain.KindScene && rule.Kind != domain.KindAutomation {
		return false, nil
	}
	actor := authn.CurrentData()
	denied := &errs.Error{Code: errs.PermissionDenied, Message: "scene access denied"}
	if !sceneManager(tenant) || !authz.Can(actor, "device", "read") {
		return false, denied
	}
	if len(actor.AuthorizedDeviceIDs) > 0 {
		// Never authorize a restricted reader using a filtered subset of a
		// dynamic target selection. History can predate the latest revision.
		targets := rule.Definition.Targets
		if len(targets.DeviceIDs) == 0 || len(targets.DeviceConfigIDs)+len(targets.AreaIDs)+len(targets.Labels)+len(targets.DeviceTypes) > 0 || targets.IncludeSubAreas {
			return false, denied
		}
		for _, id := range targets.DeviceIDs {
			if !authz.CanDevice(actor, "read", id) {
				return false, denied
			}
		}
	}
	return true, nil
}

func sceneHistoryRow(r *store.Run) RunResponse {
	return RunResponse{ID: r.ID, TenantID: r.TenantID, RuleID: r.RuleID, Status: r.Status, ReasonCode: r.ReasonCode, StartedAt: r.StartedAt, FinishedAt: r.FinishedAt}
}

func sceneRunDetail(ctx context.Context, st *store.Store, run *store.Run) (*RunResponse, error) {
	out := sceneHistoryRow(run)
	actor := authn.CurrentData()
	unavailable := &errs.Error{Code: errs.NotFound, Message: "scene run unavailable"}
	if run.DeviceID != "" && !authz.CanDevice(actor, "read", run.DeviceID) {
		return nil, unavailable
	}
	targets, err := st.ListTargets(ctx, run.ID)
	if err != nil {
		return nil, unavailable
	}
	for _, t := range targets {
		if !authz.CanDevice(actor, "read", t.DeviceID) {
			return nil, unavailable
		}
		out.Targets = append(out.Targets, TargetResponse{DeviceID: t.DeviceID, Selected: t.Selected})
	}
	steps, err := st.ListSteps(ctx, run.ID)
	if err != nil {
		return nil, unavailable
	}
	for _, s := range steps {
		out.Steps = append(out.Steps, StepResponse{Idx: s.Idx, Kind: s.Kind, Status: s.Status})
	}
	items, err := st.OutboxForRun(ctx, run.ID)
	if err != nil {
		return nil, unavailable
	}
	for _, i := range items {
		out.Outbox = append(out.Outbox, OutboxResponse{ID: i.ID, Kind: i.Kind, State: i.State})
	}
	return &out, nil
}
