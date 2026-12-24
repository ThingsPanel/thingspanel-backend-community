package platformconfig

import (
	"crypto/subtle"
	"encoding/json"
	"encore.app/internal/authcore"
	owner "encore.app/internal/runtimeowner"
	"errors"
	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"io"
	"net/http"
	"os"
	"strings"
)

// Service credentials are checked before any payload or database access.
//
//encore:api public raw sensitive method=POST path=/internal/automation/runtime-devices/register
func (s *Service) RuntimeRegister(w http.ResponseWriter, r *http.Request) {
	s.runtimeMutation(w, r, "register")
}

//encore:api public raw sensitive method=POST path=/internal/automation/runtime-devices/lifecycle
func (s *Service) RuntimeLifecycle(w http.ResponseWriter, r *http.Request) {
	s.runtimeMutation(w, r, "lifecycle")
}

func runtimeIdentity(r *http.Request) (string, string, bool) {
	token, dep := os.Getenv("TP_AUTOMATION_SERVICE_TOKEN"), os.Getenv("TP_SOURCE_DEPLOYMENT_ID")
	tenant := r.Header.Get("X-Automation-Tenant")
	id, e := uuid.Parse(tenant)
	if os.Getenv("TP_AUTOMATION_MODE") != "native" || len(token) < 32 || strings.ContainsAny(token, " \t\r\n") || dep == "" || e != nil || id == uuid.Nil || id.String() != tenant {
		return "", "", false
	}
	for name, value := range map[string]string{"Authorization": "Bearer " + token, "X-Automation-Deployment": dep, "X-Automation-Tenant": tenant} {
		if len(r.Header.Values(name)) != 1 || subtle.ConstantTimeCompare([]byte(r.Header.Get(name)), []byte(value)) != 1 {
			return "", "", false
		}
	}
	return tenant, dep, true
}

func (s *Service) runtimeMutation(w http.ResponseWriter, r *http.Request, op string) {
	w.Header().Set("Cache-Control", "no-store")
	finish := func(code int, data any) { writePlatformJSON(w, code, map[string]any{"code": code, "data": data}) }
	tenant, dep, ok := runtimeIdentity(r)
	if !ok {
		finish(401, nil)
		return
	}
	if s.database == nil || !authcore.Enabled() {
		finish(503, nil)
		return
	}
	rt, e := authcore.Load()
	if e != nil {
		finish(503, nil)
		return
	}
	db, e := gorm.Open(postgres.New(postgres.Config{Conn: s.database}), &gorm.Config{DisableAutomaticPing: true, Logger: logger.Default.LogMode(logger.Silent)})
	if e != nil {
		finish(503, nil)
		return
	}
	ctx := r.Context()
	decode := func(v any, max int64) bool {
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, max))
		if d.Decode(v) != nil || d.Decode(new(any)) != io.EOF {
			finish(400, nil)
			return false
		}
		return true
	}
	check := func(err error) bool {
		if err == nil {
			return true
		}
		code := 503
		if errors.Is(err, owner.ErrNativeRegistrationConflict) {
			code = 409
		}
		if errors.Is(err, owner.ErrNativeRegistrationInvalid) {
			code = 400
		}
		finish(code, nil)
		return false
	}
	clear := func(id string) bool { return check(owner.ClearNativeRuntimeDeviceCache(ctx, rt.Core.Redis, id)) }
	switch op {
	case "lifecycle":
		var b owner.NativeRuntimeLifecycle
		if !decode(&b, 5<<20) || !check(owner.RequireNativeCredentialOwnerReady(ctx)) || !check(owner.ApplyNativeRuntimeLifecycle(ctx, db, tenant, dep, b)) || !clear(b.DeviceID) {
			return
		}
		result := map[string]any{"deviceId": b.DeviceID, "eventId": b.EventID, "generation": b.Generation}
		if b.Kind == "template_binding" {
			result["state"] = "applied"
			result["runtimeConfiguration"] = map[string]any{"generation": b.RuntimeConfiguration.Generation, "digest": b.RuntimeConfiguration.Digest}
		}
		finish(200, result)
	case "register":
		var b owner.NativeRuntimeRegistration
		if !decode(&b, 5<<20) {
			return
		}
		confirm := r.Header.Get("X-Runtime-Confirm-Only") == "true"
		if !confirm {
			if !check(owner.RegisterNativeRuntime(ctx, db, tenant, dep, b)) || !clear(b.DeviceID) || !check(owner.RequireNativeCredentialOwnerReady(ctx)) || !check(owner.ConfirmNativeCredentialRevocation(ctx, db, b.DeviceID)) {
				return
			}
		}
		result := map[string]any{"deviceId": b.DeviceID, "eventId": b.EventID}
		if confirm || b.Change != "revocation" {
			at, err := owner.ConfirmNativeRuntimeActivation(ctx, db, tenant, dep, b)
			if err != nil {
				finish(409, nil)
				return
			}
			result["activationState"] = "active"
			result["activatedAt"] = at
		}
		finish(200, result)
	default:
		finish(404, nil)
	}
}
