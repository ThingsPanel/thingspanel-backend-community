// Package controladmission prepares durable intents. It never publishes to a broker.
package controladmission

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"
	"project/internal/brokercommands"
	"project/internal/model"
	"project/pkg/devicecontrol"
)

type Command = model.PutMessageForCommand
type Subject = devicecontrol.Subject

var (
	ErrRejected = brokercommands.ErrRejected
	ErrInvalid  = brokercommands.ErrInvalid
	ErrFenced   = brokercommands.ErrFenced
	ErrConflict = brokercommands.ErrConflict
	ErrCapacity = brokercommands.ErrCapacity
	ErrNotFound = brokercommands.ErrNotFound
)

const manualCommandIntent = "device.command"

func CheckCaller(ctx context.Context, db *gorm.DB, s Subject, resource string) error {
	if s.TenantID == "" || s.UserID == "" || s.UserID == "system:automation" || resource == "" {
		return ErrRejected
	}
	var ok bool
	err := db.WithContext(ctx).Raw(`WITH RECURSIVE subjects(id,depth) AS (SELECT ?::text,0 UNION SELECT c.v1::text,s.depth+1 FROM subjects s JOIN public.casbin_rule c ON c.ptype='g' AND c.v0=s.id WHERE s.depth<10),
 objects(id,depth) AS (SELECT ?::text,0 UNION SELECT c.v1::text,o.depth+1 FROM objects o JOIN public.casbin_rule c ON c.ptype='g2' AND c.v0=o.id WHERE o.depth<10)
 SELECT EXISTS(SELECT FROM public.users WHERE id=? AND tenant_id=? AND status='N') AND
 (NOT EXISTS(SELECT FROM objects WHERE depth=1) OR
 EXISTS(SELECT FROM public.casbin_rule p JOIN subjects s ON s.id=p.v0 JOIN objects o ON o.id=p.v1 WHERE p.ptype='p' AND p.v2='allow'))`, s.UserID, resource, s.UserID, s.TenantID).Scan(&ok).Error
	if err != nil {
		return err
	}
	if !ok {
		return ErrRejected
	}
	return nil
}

func prepareCommand(ctx context.Context, db *gorm.DB, s Subject, req Command) (brokercommands.Request, error) {
	var request brokercommands.Request
	if req.DeviceID == "" || len(req.DeviceID) > 36 || strings.TrimSpace(req.Identify) == "" || len(req.Identify) > 255 || req.Value != nil && len(*req.Value) > 9999 {
		return request, ErrInvalid
	}
	if err := CheckCaller(ctx, db, s, "api/v1/command/datas/pub"); err != nil {
		return request, err
	}
	canonical, err := CanonicalizeCommand(&req, "")
	if err != nil {
		return request, ErrInvalid
	}
	var body CanonicalCommandRequest
	if json.Unmarshal(canonical, &body) != nil {
		return request, ErrInvalid
	}
	msg := map[string]any{"method": req.Identify}
	if body.HasParams {
		msg["params"] = json.RawMessage(*req.Value)
	}
	value, err := json.Marshal(msg)
	if err != nil {
		return request, ErrInvalid
	}
	prepared, target, err := PrepareExpectedDownlink(ctx, db, &model.ExpectedData{DeviceID: req.DeviceID, TenantID: s.TenantID, SendType: "command", Payload: string(value)})
	if err != nil {
		return request, err
	}
	payload, err := json.Marshal(prepared)
	if err != nil {
		return request, err
	}
	return brokercommands.Request{TenantID: s.TenantID, CallerID: s.UserID, Intent: manualCommandIntent, DeviceID: req.DeviceID, TargetDeviceID: target, IdempotencyKey: req.IdempotencyKey, CanonicalRequest: canonical, Payload: payload, ExpiresAt: DurableCommandExpiry(&req, time.Now())}, nil
}

func persistCommand(ctx context.Context, tx *gorm.DB, s Subject, row brokercommands.Row, identify string) error {
	if err := CheckCaller(ctx, tx, s, "api/v1/command/datas/pub"); err != nil {
		return err
	}
	if err := ValidateDurableCommandSnapshot(ctx, tx, row); err != nil {
		return err
	}
	var prepared brokercommands.PreparedCommand
	if json.Unmarshal(row.Payload, &prepared) != nil {
		return ErrRejected
	}
	op, status, data := "1", "0", string(prepared.Message.Data)
	return tx.Create(&model.CommandSetLog{ID: row.ID, DeviceID: row.DeviceID, OperationType: &op, MessageID: &row.ID, Identify: &identify, Datum: &data, Status: &status, CreatedAt: row.CreatedAt}).Error
}

// SubmitValidated requires the caller to have already checked the pinned model.
func SubmitValidated(ctx context.Context, db *gorm.DB, s Subject, req Command) (string, error) {
	request, err := prepareCommand(ctx, db, s, req)
	if err != nil {
		return "", err
	}
	row, _, err := brokercommands.New(db).Submit(ctx, request, func(tx *gorm.DB, row brokercommands.Row) error { return persistCommand(ctx, tx, s, row, req.Identify) })
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", ErrNotFound
	}
	return row.ID, err
}
