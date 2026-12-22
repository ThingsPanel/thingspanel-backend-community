package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRoomRollback(t *testing.T) {
	for _, scenario := range []string{"confirm", "preview", "foreign", "version", "unowned", "extra-binding", "extra-policy", "unknown", "no-change", "resume", "malformed"} {
		t.Run(scenario, func(t *testing.T) {
			device, policy := "sensor", "policy"
			if scenario == "foreign" {
				device = "other"
			}
			if scenario == "extra-policy" {
				policy = "other"
			}
			rule, buildErr := roomAlarmWithPolicy("测试 高温", device, 30, policy)
			if buildErr != nil {
				t.Fatal(buildErr)
			}
			rule["id"] = "rule"
			rule["version"] = 2
			rule["enabled"] = true
			if scenario == "resume" {
				rule["enabled"] = false
				rule["version"] = 3
			}
			if scenario == "version" {
				rule["version"] = 9
			}
			writes := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "GET /automation-core/v1/rules/rule":
					json.NewEncoder(w).Encode(rule)
				case "GET /automation-core/v1/rules/rule/bindings":
					switch scenario {
					case "extra-binding":
						fmt.Fprint(w, `{"bindings":[{"id":"b","rule_id":"rule","device_id":"other","enabled":true,"source":"device"}]}`)
					case "malformed":
						fmt.Fprint(w, `{}`)
					default:
						fmt.Fprint(w, `{"bindings":null,"note":"none"}`)
					}
				case "POST /automation-core/v1/rules/rule/enabled":
					writes++
					var req struct {
						Version int
						Enabled *bool
					}
					if json.NewDecoder(r.Body).Decode(&req) != nil || req.Version != 2 || req.Enabled == nil || *req.Enabled {
						t.Error("unconditional or unsafe write")
					}
					if scenario != "no-change" {
						rule["enabled"] = false
						rule["version"] = 3
					}
					if scenario == "unknown" {
						w.WriteHeader(503)
					}
					fmt.Fprint(w, `{}`)
				default:
					t.Errorf("unexpected call %s", r.URL.Path)
				}
			}))
			defer srv.Close()
			j := roomJob{spec: roomSpec{Name: "测试", Threshold: 30}, state: roomState{Device: "sensor", Alarm: "rule", EnabledVersion: 2, NotifyPolicyID: "policy", Digest: strings.Repeat("f", 64)}, c: newClient(srv.URL, "token", "", time.Second), path: filepath.Join(t.TempDir(), "state")}
			if scenario == "unowned" {
				j.state.EnabledVersion = 0
			}
			e := j.rollback(scenario != "preview")
			switch scenario {
			case "confirm", "resume", "unknown":
				var saved roomState
				raw, err := os.ReadFile(j.path)
				if e != nil || err != nil || json.Unmarshal(raw, &saved) != nil || saved.EnabledVersion != 0 || saved.Device != "sensor" || saved.NotifyPolicyID != "policy" || j.stage != "rolled-back" {
					t.Fatal(e, err, saved, j.stage)
				}
				if e = j.rollback(true); e != nil || j.stage != "rollback-noop" {
					t.Fatal(e, j.stage)
				}
			case "preview":
				if e != nil || j.stage != "rollback-plan" || len(j.changes) != 1 {
					t.Fatal(e, j.stage)
				}
			default:
				if e == nil {
					t.Fatal("failure reported as success")
				}
			}
			expected := 0
			if scenario == "confirm" || scenario == "unknown" || scenario == "no-change" {
				expected = 1
			}
			if writes != expected {
				t.Fatal(writes)
			}
		})
	}
}
