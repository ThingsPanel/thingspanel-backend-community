package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRoomEventDetection(t *testing.T) {
	for _, tc := range []struct {
		response string
		want     bool
		fail     bool
	}{
		{`{"valid":true}`, false, false},
		{`{"valid":false,"issues":[{"field":"alarm","code":"event_alarm_required"}]}`, true, false},
		{`{"valid":false,"issues":[{"field":"trigger","code":"unknown"}]}`, false, true},
		{`{"valid":false,"issues":[{"field":"alarm","code":"event_alarm_required"},{"field":"trigger","code":"invalid"}]}`, false, true},
		{`{}`, false, true},
	} {
		t.Run(tc.response, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "POST" || r.URL.Path != "/v1/rule-validation" {
					t.Fatal("unexpected operation")
				}
				fmt.Fprint(w, tc.response)
			}))
			defer srv.Close()
			newMode, e := roomEventRequired(newClient(srv.URL, "", "", time.Second), "Room", "sensor", 35, "")
			if newMode != tc.want || (e != nil) != tc.fail {
				t.Fatal(newMode, e)
			}
		})
	}
}

func TestRoomEventLifecycle(t *testing.T) {
	for _, scenario := range []string{"success", "preview", "create-rejected", "link-enable-rejected", "link-enable-unknown", "policy-enable-unknown", "dashboard-fail", "scope-drift", "foreign-link", "stale-notify", "repeat"} {
		t.Run(scenario, func(t *testing.T) {
			var rules = map[string]roomObject{}
			var keys = map[string]string{}
			var writes []string
			notify := ""
			if scenario == "stale-notify" {
				notify = "group"
			}
			send := func(w http.ResponseWriter, v any) { json.NewEncoder(w).Encode(v) }
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				path := strings.TrimPrefix(r.URL.Path, "/automation-core")
				switch {
				case r.URL.Path == "/api/v2/notification-groups/group":
					send(w, roomObject{"code": 200, "data": roomObject{"id": "group", "revision": 1, "enabled": true, "bindings": []any{roomObject{"bindingId": "b"}}}})
				case r.URL.Path == "/api/v2/notification-policy-publications":
					send(w, roomObject{"data": roomObject{"nativeGroupId": "group", "groupRevision": 1, "effectiveGroupRevision": 2, "published": true, "ready": true, "status": "published", "eventType": "alarm"}})
				case r.URL.Path == "/thingsvis-api/dashboards/board":
					if scenario == "dashboard-fail" {
						w.WriteHeader(503)
						return
					}
					node := func(k string) roomObject {
						return roomObject{"type": "interaction/value-card", "data": []any{roomObject{"expression": "{{ ds.s.data." + k + " }}"}}}
					}
					send(w, roomObject{"id": "board", "dataSources": []any{roomObject{"id": "s", "type": "PLATFORM_FIELD", "config": roomObject{"deviceId": "sensor", "requestedFields": []string{"temperature", "humidity", "pressure"}}}}, "nodes": []any{node("temperature"), node("humidity"), node("pressure"), roomObject{"type": "chart/realtime-history-curve", "props": roomObject{"config": roomObject{"data": roomObject{"deviceId": "sensor", "metricKeys": []string{"temperature"}}}}}}})
				case path == "/v1/rule-validation":
					send(w, roomObject{"valid": true})
				case path == "/v1/rules" && r.Method == "POST":
					var in roomObject
					if json.NewDecoder(r.Body).Decode(&in) != nil {
						t.Fatal("invalid body")
					}
					def := in["definition"].(roomObject)
					id := "policy"
					if def["kind"] == "automation" {
						id = "link"
						if rules["policy"]["enabled"] != true {
							t.Fatal("link created before enabled policy")
						}
					}
					if in["enabled"] != false || in["request_id"] != r.Header.Get("Idempotency-Key") {
						t.Fatal("unsafe create")
					}
					key := r.Header.Get("Idempotency-Key")
					if !validNativeIdempotencyKey(key) {
						t.Fatal("invalid key")
					}
					writes = append(writes, "create-"+id)
					if id == "link" && scenario == "create-rejected" {
						w.WriteHeader(400)
						send(w, roomObject{"code": "invalid_argument"})
						return
					}
					if prior := keys[key]; prior != "" {
						send(w, rules[prior])
						return
					}
					in["id"] = id
					in["version"] = 1
					rules[id] = in
					keys[key] = id
					send(w, in)
				case strings.HasSuffix(path, "/change-preview"):
					dev := "sensor"
					if scenario == "scope-drift" {
						dev = "other"
					}
					send(w, roomObject{"ruleId": "link", "token": "pv1:fixture", "scope": roomObject{"deviceIds": []string{dev}, "deviceCount": 1, "templateDeviceCount": 0, "truncated": false}})
				case strings.HasSuffix(path, "/bindings"):
					send(w, roomObject{"bindings": []any{}})
				case strings.HasSuffix(path, "/enabled") && r.Method == "POST":
					id := strings.Split(path, "/")[3]
					v := rules[id]
					var req struct {
						Version int
						Enabled bool
					}
					if json.NewDecoder(r.Body).Decode(&req) != nil || v == nil || req.Version != v["version"] {
						t.Fatal("wrong version or rule")
					}
					writes = append(writes, fmt.Sprintf("%s-%t", id, req.Enabled))
					if id == "link" && req.Enabled && scenario == "link-enable-rejected" {
						w.WriteHeader(400)
						send(w, roomObject{"code": "invalid_argument"})
						return
					}
					v["version"] = req.Version + 1
					v["enabled"] = req.Enabled
					if req.Enabled && (id == "link" && scenario == "link-enable-unknown" || id == "policy" && scenario == "policy-enable-unknown") {
						send(w, roomObject{})
						return
					}
					send(w, v)
				case strings.HasPrefix(path, "/v1/rules/"):
					id := strings.TrimPrefix(path, "/v1/rules/")
					v := rules[id]
					if v == nil {
						w.WriteHeader(404)
						return
					}
					send(w, v)
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					w.WriteHeader(400)
				}
			}))
			defer srv.Close()
			t.Setenv("TPCTL_AUX_BASE_URL", srv.URL)
			t.Setenv("TPCTL_THINGSVIS_TOKEN", "fixture")
			c := newClient(srv.URL, "fixture", "", time.Second)
			core := *c
			core.baseURL += "/automation-core"
			j := roomJob{spec: roomSpec{Name: "A", Threshold: 35}, c: c, path: filepath.Join(t.TempDir(), "state"), apply: true, confirm: true, state: roomState{Digest: strings.Repeat("a", 64), AlarmMode: roomEventMode, Device: "sensor", Dashboard: "board", NotifyPolicyID: notify}}
			if notify != "" {
				j.state.NotifyRevision = 1
			}
			if e := j.ensureEventDraft(&core); e != nil {
				t.Fatal(e)
			}
			if len(writes) != 1 || rules["policy"]["enabled"] != false || rules["link"] != nil {
				t.Fatal("apply not disabled", writes)
			}
			if e := j.ensureEventDraft(&core); e != nil {
				t.Fatal(e)
			}
			if len(writes) != 1 {
				t.Fatal("duplicate apply")
			}
			j.apply = false
			j.confirm = false
			if e := j.armEvent(&core); e != nil {
				t.Fatal(e)
			}
			if len(writes) != 1 {
				t.Fatal("preview wrote resources")
			}
			if scenario == "preview" {
				return
			}
			j.confirm = true
			e := j.armEvent(&core)
			switch scenario {
			case "success", "repeat", "foreign-link":
				if e != nil || j.state.AlarmLink != "link" || j.state.Alarm != "policy" || j.state.EnabledVersion != 2 || j.state.PolicyEnabledVersion != 2 {
					t.Fatal(e, j.state, writes)
				}
				n := len(writes)
				if e = j.armEvent(&core); e != nil || len(writes) != n {
					t.Fatal("duplicate arm", e, writes)
				}
				if scenario == "foreign-link" {
					rules["link"]["version"] = 9
					if e = j.rollbackEvent(&core, true); e == nil || len(writes) != n {
						t.Fatal("foreign rule mutated")
					}
					return
				}
				if e = j.rollbackEvent(&core, false); e != nil || len(writes) != n {
					t.Fatal("rollback preview wrote", e)
				}
				if e = j.rollbackEvent(&core, true); e != nil || rules["policy"]["enabled"] != false || rules["link"]["enabled"] != false {
					t.Fatal(e, writes)
				}
				if strings.Join(writes[len(writes)-2:], ",") != "link-false,policy-false" {
					t.Fatal(writes)
				}
				if scenario == "repeat" {
					n = len(writes)
					if e = j.armEvent(&core); e != nil {
						t.Fatal(e)
					}
					if len(writes) != n+2 {
						t.Fatal("duplicate draft or missed enable", writes)
					}
				}
			case "stale-notify":
				if e == nil || len(writes) != 1 {
					t.Fatal(e, writes)
				}
			case "link-enable-unknown":
				if e == nil || e.Code != "rollback_required" || rules["link"]["enabled"] != true || j.state.EnabledVersion != 0 {
					t.Fatal("unknown active ownership mislabeled", e, writes)
				}
			case "policy-enable-unknown":
				if e == nil || e.Code != "outcome_unknown" || rules["policy"]["enabled"] != true || j.state.PolicyEnabledVersion != 0 || rules["link"] != nil {
					t.Fatal(e, writes)
				}
			default:
				if e == nil || e.Code != "activation_rolled_back" || rules["policy"]["enabled"] != false || j.state.PolicyEnabledVersion != 0 || j.state.EnabledVersion != 0 {
					t.Fatal(e, j.state, writes)
				}
				if rules["link"] != nil && rules["link"]["enabled"] != false {
					t.Fatal("left an active link")
				}
			}
		})
	}
}
