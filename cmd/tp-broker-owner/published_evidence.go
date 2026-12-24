package main

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"gorm.io/gorm"
	"project/internal/brokerstate"
	"project/pkg/devicecontrol"
)

// Historical values require an identity distinct from connectivity readers.
// Tenant, runtime device and model are supplied by the authenticated native
// device owner. Never accept an end-user session on this internal route.
func withPublishedEvidence(next http.Handler, token string, db *gorm.DB) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/runtime/published-evidence" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodPost {
			w.WriteHeader(405)
			return
		}
		if len(token) < 32 || len(r.Header.Values("Authorization")) != 1 || subtle.ConstantTimeCompare([]byte("Bearer "+token), []byte(r.Header.Get("Authorization"))) != 1 {
			w.WriteHeader(401)
			return
		}
		var req struct {
			Tenant, Device, Snapshot string
			Model                    json.RawMessage
			Window                   *devicecontrol.TelemetryEvidenceRequest
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20))
		dec.DisallowUnknownFields()
		if dec.Decode(&req) != nil || dec.Decode(new(any)) != io.EOF || strings.TrimSpace(req.Tenant) == "" || len(req.Tenant) > 128 || strings.TrimSpace(req.Device) == "" || len(req.Device) > 128 || req.Snapshot == "" || len(req.Snapshot) > 128 {
			w.WriteHeader(400)
			return
		}
		ctx := r.Context()
		var count int64
		if err := db.WithContext(ctx).Table("devices").Where("tenant_id=? AND id=? AND is_enabled=? AND activate_flag=?", req.Tenant, req.Device, "enabled", "active").Count(&count).Error; err != nil {
			w.WriteHeader(503)
			return
		}
		if count != 1 {
			w.WriteHeader(404)
			return
		}
		state, err := brokerstate.New(db).InspectCurrent(ctx, req.Tenant, req.Device)
		if err != nil {
			w.WriteHeader(503)
			return
		}
		out := map[string]any{"tenant": req.Tenant, "device": req.Device, "snapshot": req.Snapshot, "state": state}
		if req.Window != nil {
			items, truncated, err := devicecontrol.ReadPublishedTelemetry(ctx, db, req.Tenant, req.Device, *req.Window, req.Model)
			if errors.Is(err, devicecontrol.ErrTelemetryEvidenceInvalid) || errors.Is(err, devicecontrol.ErrTelemetryEvidenceUnsupported) {
				w.WriteHeader(422)
				return
			}
			if err != nil {
				w.WriteHeader(503)
				return
			}
			out["items"] = items
			out["truncated"] = truncated
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	})
}
