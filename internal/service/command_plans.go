package service

import (
	"github.com/ThingsPanel/thingspanel-common-components/pkg/devicecommand"

	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/spf13/viper"
	"gorm.io/gorm"
	"project/internal/brokercommands"
	"project/internal/brokersemantic"
	"project/internal/brokerstate"
	"project/internal/model"
	"project/pkg/constant"
	"project/pkg/global"
	"project/pkg/utils"
)

const plannedCommandIntent = devicecommand.PlanIntent

type CommandPlanPreview struct {
	PlanID                string              `json:"plan_id"`
	PlanHash              string              `json:"plan_hash"`
	StateVersion          string              `json:"state_version"`
	ExpiresAt             time.Time           `json:"expires_at"`
	Command               json.RawMessage     `json:"command"`
	SemanticPins          brokersemantic.Pins `json:"semantic_pins"`
	AuthorizationRequired bool                `json:"authorization_required"`
}

type CommandPlanUse = devicecommand.PlanUse
type commandPlanInput = devicecommand.PlanInput[brokersemantic.Pins]

func commandPlansAvailable() bool {
	return isIngressV1Commands() && viper.GetBool("mqtt.route_fencing") && viper.GetBool("mqtt.command_plans_enabled")
}

var planErrors = devicecommand.PlanErrors{
	Invalid: brokercommands.ErrInvalid, Rejected: brokercommands.ErrRejected,
	Fenced: brokercommands.ErrFenced, Conflict: brokercommands.ErrConflict,
}

// PreviewCommandPlan freezes a deterministic command using the existing
// command preparation owner. It neither grants authority nor publishes bytes.
func (c *CommandData) PreviewCommandPlan(ctx context.Context, claims *utils.UserClaims, token string, req *model.PutMessageForCommand) (CommandPlanPreview, error) {
	if ctx == nil {
		return CommandPlanPreview{}, brokercommands.ErrInvalid
	}
	if !commandPlansAvailable() {
		return CommandPlanPreview{}, ErrBrokerSemanticUnsupported
	}
	if req == nil {
		return CommandPlanPreview{}, brokercommands.ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	evidence, err := GroupApp.Device.BrokerSemanticEvidence(ctx, claims, token, req.DeviceID)
	if err != nil {
		return CommandPlanPreview{}, err
	}
	if err := brokersemantic.ValidateCommand(evidence.Description, req.Identify, req.Value); err != nil {
		return CommandPlanPreview{}, err
	}
	semanticSHA, err := devicecommand.SemanticDigest(evidence.Description)
	if err != nil {
		return CommandPlanPreview{}, err
	}
	copyReq := *req
	copyReq.IdempotencyKey = ""
	if copyReq.ExpiresAt == nil {
		expiry := time.Now().Add(30 * time.Second).UnixMilli()
		copyReq.ExpiresAt = &expiry
	}
	var preview CommandPlanPreview
	_, err = c.commandPutMessageWithResult(ctx, claims.ID, &copyReq, strconv.Itoa(constant.Manual), claims.TenantID, true, func(entry durablePreparation) (string, error) {
		entry.Request.Intent = plannedCommandIntent
		input := commandPlanInput{Command: entry.Request.CanonicalRequest, SemanticPins: evidence.Description.Pins, SemanticSHA256: semanticSHA}
		encoded, err := json.Marshal(input)
		if err != nil {
			return "", err
		}
		entry.Request.CanonicalRequest = encoded
		var stateSHA []byte
		// Obtain a candidate version under the root binding; CreatePlan rechecks
		// it under the same admission lock order before saving the preview.
		err = global.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var binding struct{ Phase string }
			if err := tx.Raw(`SELECT phase FROM broker_transport_bindings WHERE tenant_id=? AND device_id=? FOR UPDATE`, claims.TenantID, entry.Request.TargetDeviceID).Scan(&binding).Error; err != nil {
				return err
			}
			if binding.Phase != "active" {
				return brokercommands.ErrFenced
			}
			var err error
			stateSHA, err = brokerstate.CommandContext(ctx, tx, claims.TenantID, entry.Request.DeviceID, entry.Request.TargetDeviceID)
			return err
		})
		if err != nil {
			return "", err
		}
		plan, err := brokercommands.New(global.DB).CreatePlan(ctx, entry.Request, stateSHA, validateCommandPlanContext)
		if err != nil {
			return "", err
		}
		preview = CommandPlanPreview{PlanID: plan.ID, PlanHash: hex.EncodeToString(plan.PlanSHA256), StateVersion: hex.EncodeToString(plan.ContextSHA256), ExpiresAt: plan.ExpiresAt, Command: input.Command, SemanticPins: input.SemanticPins, AuthorizationRequired: true}
		return plan.ID, nil
	})
	return preview, err
}

func validateCommandPlanContext(ctx context.Context, tx *gorm.DB, p brokercommands.Plan) error {
	row := brokercommands.Row{TenantID: p.TenantID, CallerID: p.CallerID, Intent: manualCommandIntent, DeviceID: p.DeviceID, TargetDeviceID: p.TargetDeviceID, Payload: p.Payload}
	return planErrors.CheckContext(p.Intent, p.ContextSHA256, brokerstate.ErrFenced,
		func() error { return ValidateDurableCommandCaller(ctx, tx, row) },
		func() error { return ValidateDurableCommandSnapshot(ctx, tx, row) },
		func() ([]byte, error) {
			return brokerstate.CommandContext(ctx, tx, p.TenantID, p.DeviceID, p.TargetDeviceID)
		})
}

func validatedPlanUse(ctx context.Context, claims *utils.UserClaims, token, id string, use CommandPlanUse) (brokercommands.Plan, []byte, error) {
	if !commandPlansAvailable() {
		return brokercommands.Plan{}, nil, ErrBrokerSemanticUnsupported
	}
	if err := ValidateBrokerSubject(ctx, claims, token); err != nil {
		return brokercommands.Plan{}, nil, err
	}
	if err := ValidateDurableCommandCaller(ctx, global.DB, brokercommands.Row{TenantID: claims.TenantID, CallerID: claims.ID, Intent: manualCommandIntent}); err != nil {
		return brokercommands.Plan{}, nil, err
	}
	hash, err := hex.DecodeString(use.PlanHash)
	if err != nil || len(hash) != 32 {
		return brokercommands.Plan{}, nil, brokercommands.ErrInvalid
	}
	plan, err := brokercommands.New(global.DB).GetPlan(ctx, claims.TenantID, claims.ID, id)
	if err != nil {
		return plan, nil, err
	}
	if err := planErrors.CheckIdentity(plan.Intent, hash, plan.PlanSHA256); err != nil {
		return plan, nil, err
	}
	return plan, hash, nil
}

func runCommandPlan(ctx context.Context, claims *utils.UserClaims, token, id string, use CommandPlanUse, action devicecommand.PlanAction) (string, error) {
	return devicecommand.RunPlan(ctx, action, planErrors, func(ctx context.Context) (devicecommand.Plan, error) {
		p, hash, err := validatedPlanUse(ctx, claims, token, id, use)
		if err != nil {
			return devicecommand.Plan{}, err
		}
		return devicecommand.Plan{ID: p.ID, TenantID: p.TenantID, CallerID: p.CallerID, DeviceID: p.DeviceID, Hash: hash, Submitted: p.CommandID != nil, Payload: p.Payload, CanonicalRequest: p.CanonicalRequest}, nil
	}, func(ctx context.Context, deviceID string) (brokersemantic.Pins, string, error) {
		evidence, err := GroupApp.Device.BrokerSemanticEvidence(ctx, claims, token, deviceID)
		if err != nil {
			return brokersemantic.Pins{}, "", err
		}
		digest, err := devicecommand.SemanticDigest(evidence.Description)
		return evidence.Description.Pins, digest, err
	}, func(ctx context.Context, p devicecommand.Plan, command json.RawMessage) (string, error) {
		store := brokercommands.New(global.DB)
		if action == devicecommand.AuthorizePlan {
			return store.AuthorizePlan(ctx, p.TenantID, p.CallerID, p.ID, p.Hash, validateCommandPlanContext)
		}
		var prepared brokercommands.PreparedCommand
		var canonical canonicalCommandRequest
		if json.Unmarshal(p.Payload, &prepared) != nil || json.Unmarshal(command, &canonical) != nil {
			return "", brokercommands.ErrRejected
		}
		entry := durablePreparation{Prepared: prepared, Identify: canonical.Identify, OperationType: strconv.Itoa(constant.Manual)}
		row, _, err := store.SubmitPlan(ctx, p.TenantID, p.CallerID, p.ID, p.Hash, use.AuthorizationID, use.IdempotencyKey, validateCommandPlanContext, func(tx *gorm.DB, row brokercommands.Row) error { return persistPreparedCommand(ctx, tx, row, entry) })
		if err != nil {
			return "", err
		}
		return row.ID, nil
	})
}

// AuthorizeCommandPlan belongs only to a human confirmation route; it is never
// registered in model tools. Models cannot manufacture this server record.
func (c *CommandData) AuthorizeCommandPlan(ctx context.Context, claims *utils.UserClaims, token, id string, use CommandPlanUse) (string, error) {
	return runCommandPlan(ctx, claims, token, id, use, devicecommand.AuthorizePlan)
}

func (c *CommandData) SubmitCommandPlan(ctx context.Context, claims *utils.UserClaims, token, id string, use CommandPlanUse) (string, error) {
	return runCommandPlan(ctx, claims, token, id, use, devicecommand.SubmitPlan)
}

// validatePlannedCommandFinal executes again in the existing dispatcher under
// the root binding lock; no separate AI queue or MQTT client exists.
func validatePlannedCommandFinal(ctx context.Context, tx *gorm.DB, row brokercommands.Row) error {
	if !commandPlansAvailable() {
		return brokercommands.ErrRejected
	}
	var p brokercommands.Plan
	if err := tx.Where("tenant_id=? AND caller_id=? AND command_id=?", row.TenantID, row.CallerID, row.ID).Take(&p).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return brokercommands.ErrRejected
		}
		return err
	}
	dispatch := devicecommand.DispatchPlan{AuthorizationID: p.AuthorizationID, RevokedAt: p.RevokedAt, CommandID: p.CommandID, ExpiresAt: p.ExpiresAt, RouteCell: p.RouteCell, RouteEpoch: p.RouteEpoch}
	if !dispatch.Valid(time.Now(), row.ID, row.RouteCell, row.RouteEpoch) {
		return brokercommands.ErrRejected
	}
	return validateCommandPlanContext(ctx, tx, p)
}
