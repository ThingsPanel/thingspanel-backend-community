package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"project/internal/brokercontrol"
	"project/internal/brokerstate"
	"strings"
)

type inspectEvidence func(context.Context, string, string) (brokerstate.Evidence, error)

// A dedicated service identity is required. Neither device credentials nor
// the broker's control-plane token confer read access across tenants.
type inspectEvidenceBatch func(context.Context, string, []string) ([]brokerstate.Summary, error)

type inspectTopics func(context.Context, string, string) (brokercontrol.ConnectionTopics, error)

func withEvidence(next http.Handler, token string, inspect inspectEvidence, batch inspectEvidenceBatch, topics inspectTopics) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		isBatch := r.URL.Path == "/v1/runtime/evidence/batch"
		isTopics := r.URL.Path == "/v1/runtime/connection-topics"
		if !isTopics && !isBatch && r.URL.Path != "/v1/runtime/evidence" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != "POST" {
			w.WriteHeader(405)
			return
		}
		if len(token) < 32 || len(r.Header.Values("Authorization")) != 1 || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
			w.WriteHeader(401)
			return
		}
		if isBatch {
			var req struct {
				Tenant    string
				DeviceIDs []string
			}
			dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
			dec.DisallowUnknownFields()
			if dec.Decode(&req) != nil || dec.Decode(&struct{}{}) != io.EOF || strings.TrimSpace(req.Tenant) == "" || len(req.Tenant) > 128 || len(req.DeviceIDs) == 0 || len(req.DeviceIDs) > 200 {
				w.WriteHeader(400)
				return
			}
			seen := map[string]bool{}
			for _, id := range req.DeviceIDs {
				if strings.TrimSpace(id) == "" || len(id) > 36 || seen[id] {
					w.WriteHeader(400)
					return
				}
				seen[id] = true
			}
			rows, err := batch(r.Context(), req.Tenant, req.DeviceIDs)
			if errors.Is(err, brokerstate.ErrDeviceUnavailable) {
				w.WriteHeader(404)
				return
			}
			if err != nil {
				w.WriteHeader(503)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"tenant": req.Tenant, "items": rows})
			return
		}
		var req struct {
			Tenant string
			Device string
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
		dec.DisallowUnknownFields()
		if dec.Decode(&req) != nil || dec.Decode(&struct{}{}) != io.EOF || strings.TrimSpace(req.Tenant) == "" || strings.TrimSpace(req.Device) == "" || len(req.Device) > 128 || len(req.Tenant) > 128 {
			w.WriteHeader(400)
			return
		}
		if isTopics {
			out, err := topics(r.Context(), req.Tenant, req.Device)
			if err != nil {
				w.WriteHeader(503)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"tenant": req.Tenant, "device": req.Device, "topics": out})
			return
		}
		e, err := inspect(r.Context(), req.Tenant, req.Device)
		if errors.Is(err, brokerstate.ErrDeviceUnavailable) {
			w.WriteHeader(404)
			return
		}
		if err != nil {
			w.WriteHeader(503)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"tenant": req.Tenant, "device": e.DeviceID, "status": e.Status, "fresh": e.Fresh, "asOf": e.AsOf})
	})
}
