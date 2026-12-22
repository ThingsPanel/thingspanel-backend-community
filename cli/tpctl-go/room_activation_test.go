package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"
)

func TestRoomArmCompensation(t *testing.T) {
	for _, s := range []string{"preview", "failure", "drift", "old-scope", "changed-group", "missing-notification-binding", "response-lost"} {
		t.Run(s, func(t *testing.T) {
			rule, _ := roomAlarmWithPolicy("A 高温", "device", 30, "group")
			rule["id"] = "rule"
			rule["version"] = 1
			if s == "old-scope" {
				delete(rule["definition"].(map[string]any), "trigger_scope")
			}
			var writes int
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				send := func(v any) { json.NewEncoder(w).Encode(v) }
				switch r.Method + " " + r.URL.Path {
				case "GET /automation-core/v1/rules/rule":
					send(rule)
				case "GET /automation-core/v1/rules/rule/bindings":
					send(roomObject{"bindings": []any{}})
				case "GET /api/v2/notification-groups/group":
					revision := 2
					if s == "changed-group" {
						revision++
					}
					bindings := []any{roomObject{"bindingId": "b"}}
					if s == "missing-notification-binding" {
						bindings = nil
					}
					send(roomObject{"code": 200, "data": roomObject{"id": "group", "enabled": true, "revision": revision, "bindings": bindings}})
				case "POST /automation-core/v1/rules/rule/enabled":
					var req struct {
						Version int
						Enabled *bool
					}
					if json.NewDecoder(r.Body).Decode(&req) != nil || req.Enabled == nil || *req.Enabled != (writes == 0) || req.Version != writes+1 {
						t.Error("unsafe change")
						w.WriteHeader(400)
						return
					}
					writes++
					rule["enabled"] = *req.Enabled
					rule["version"] = req.Version + 1
					if s == "response-lost" {
						send(roomObject{})
						return
					}
					send(rule)
				case "GET /thingsvis-api/dashboards/board":
					if s == "drift" {
						rule["version"] = 8
					}
					w.WriteHeader(503)
				default:
					t.Error(r.Method, r.URL.Path)
					w.WriteHeader(400)
				}
			}))
			defer srv.Close()
			t.Setenv("TPCTL_AUX_BASE_URL", srv.URL)
			t.Setenv("TPCTL_THINGSVIS_TOKEN", "test")
			c := newClient(srv.URL, "operator", "", time.Second)
			core := *c
			core.baseURL += "/automation-core"
			j := roomJob{spec: roomSpec{Name: "A", Threshold: 30}, c: c, path: filepath.Join(t.TempDir(), "state"), confirm: s != "preview", state: roomState{Digest: roomHash(s), Alarm: "rule", Dashboard: "board", Device: "device", NotifyPolicyID: "group", NotifyRevision: 2}}
			e := j.arm(&core)
			switch s {
			case "preview":
				if e != nil || writes != 0 || j.stage != "arm-plan" {
					t.Fatal(e)
				}
			case "failure":
				if e == nil || e.Code != "activation_rolled_back" || writes != 2 || j.state.EnabledVersion != 0 || rule["enabled"] != false {
					t.Fatal(e, writes)
				}
			case "drift":
				if e == nil || e.Code != "rollback_required" || writes != 1 || j.state.EnabledVersion != 2 {
					t.Fatal(e, writes)
				}
			case "response-lost":
				if e == nil || e.ExitCode != exitUnknownOutcome || writes != 1 {
					t.Fatal(e, writes)
				}
			default:
				if e == nil || writes != 0 {
					t.Fatal(e, writes)
				}
			}
		})
	}
}
