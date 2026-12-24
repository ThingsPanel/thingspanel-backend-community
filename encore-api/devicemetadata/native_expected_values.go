package devicemetadata

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"time"
	"unicode/utf8"

	"encore.app/internal/communityclient"
	"encore.app/internal/nativehttp"
	"encore.dev"
	"encore.dev/beta/errs"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type expectedValues struct {
	Kind    string                     `json:"sendType"`
	Payload map[string]json.RawMessage `json:"payload"`
	Expiry  *time.Time                 `json:"expiresAt"`
	Label   *string                    `json:"label"`
}

// Keep the admission record after cancellation so a late retry cannot recreate work.
func scheduleValues(ctx context.Context, tx pgx.Tx, tenant, subject, device, id string, body []byte) error {
	var input expectedValues
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	bad := &errs.Error{Code: errs.InvalidArgument, Message: "invalid expected values"}
	if !json.Valid(body) || rejectDuplicateJSONKeys(body) != nil || decoder.Decode(&input) != nil || (input.Kind != "attribute" && input.Kind != "telemetry") || len(input.Payload) == 0 || (input.Label != nil && utf8.RuneCountInString(*input.Label) > 100) {
		return bad
	}
	payload, err := json.Marshal(input.Payload)
	if err != nil || len(payload) > 9999 {
		return bad
	}
	canonical, err := canonicalNativeWriteBody(body)
	if err != nil {
		return bad
	}
	if err = checkRuntimePolicy(ctx, tx, tenant, subject, "api/v1/expected/data"); err != nil {
		return err
	}
	digest := sha256.Sum256(canonical)
	tag, err := tx.Exec(ctx, "INSERT INTO public.expected_admissions(request_id,body_digest) VALUES($1,$2) ON CONFLICT DO NOTHING", id, digest[:])
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		var match bool
		if err = tx.QueryRow(ctx, "SELECT body_digest=$2 FROM public.expected_admissions WHERE request_id=$1", id, digest[:]).Scan(&match); err != nil {
			return err
		}
		if !match {
			return nativeCommandConflict("idempotency key already used")
		}
		return nil
	}
	if input.Expiry != nil && !input.Expiry.After(time.Now()) {
		return bad
	}
	return persistExpected(ctx, tx, tenant, subject, device, id, input.Kind, payload, input.Expiry, input.Label)
}

func scheduleExpectedRequest(w http.ResponseWriter, r *http.Request) (string, error) {
	identity, err := currentNativeDeviceControlIdentity()
	if err != nil {
		return "", err
	}
	raw, err := mustRawTenantID()
	if err != nil || normalizePrincipalID(raw) != identity.tenantID || os.Getenv("TP_MQTT_INPUT_PROFILE") != "ingress_v1" {
		return "", &errs.Error{Code: errs.PermissionDenied, Message: "expected messages unavailable"}
	}
	if _, err = parseNativeReadValues(r, nil); err != nil {
		return "", err
	}
	deviceID, err := nativeReadUUID(encore.CurrentRequest().PathParams.Get("deviceID"))
	if err != nil {
		return "", err
	}
	key, err := nativeDeviceWriteKey(r)
	if err != nil {
		return "", err
	}
	body, err := nativeDeviceWriteBody(w, r)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	device, err := loadRuntimeDeviceID(ctx, identity.nativeDeviceReadIdentity, deviceID)
	if err != nil {
		return "", err
	}
	pool, err := expectedPool()
	if err != nil {
		return "", runtimeUpstreamError(err)
	}
	scope, _ := json.Marshal([]string{"expected-values", raw, identity.subjectID, device, key})
	id := uuid.NewHash(sha256.New(), uuid.NameSpaceURL, scope, 8).String()
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error { return scheduleValues(ctx, tx, raw, identity.subjectID, device, id, body) })
	if errors.Is(err, communityclient.ErrRejected) {
		return "", &errs.Error{Code: errs.PermissionDenied, Message: "expected message rejected"}
	}
	var problem *errs.Error
	if err != nil && !errors.As(err, &problem) {
		return "", runtimeUpstreamError(err)
	}
	return id, err
}

//encore:api auth raw sensitive method=POST path=/api/v2/devices/:deviceID/expected-messages
func (s *Service) ScheduleExpectedValues(w http.ResponseWriter, r *http.Request) {
	rid := newID()
	id, err := scheduleExpectedRequest(w, r)
	if err != nil {
		writeNativeDeviceOperationError(w, r, rid, err)
		return
	}
	nativehttp.WriteJSON(w, rid, r.URL.Path, 202, "", map[string]any{"data": map[string]string{"id": id}, "meta": RequestMeta{RequestID: rid}})
}
