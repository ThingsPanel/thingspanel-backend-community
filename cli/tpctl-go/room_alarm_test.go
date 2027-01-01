package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestRoomAlarmDraft(t *testing.T) {
	for _, mode := range []string{"create", "verify", "invalid", "enabled", "event-source", "wrong-source", "extra-target", "lost-scope", "broader-scope", "wrong-policy", "legacy", "wrong-preview", "truncated"} {
		t.Run(mode, func(t *testing.T) {
			body, _ := roomAlarm("room", "sensor", 31.5)
			body["id"] = "draft"
			if mode == "enabled" {
				body["enabled"] = true
			}
			def := body["definition"].(map[string]any)
			switch mode {
			case "lost-scope", "legacy":
				delete(def, "trigger_scope")
			case "broader-scope":
				def["trigger_scope"].(map[string]any)["device_config_ids"] = []string{"template"}
			case "wrong-policy":
				def["alarm"].(map[string]any)["notify_policy_id"] = "unapproved"
			}
			if mode == "event-source" {
				def["alarm"].(map[string]any)["sources"] = []string{"detector", "event"}
			}
			if mode == "extra-target" {
				def["targets"].(map[string]any)["area_ids"] = []string{"other"}
			}
			writes := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "POST /v1/rule-validation":
					fmt.Fprintf(w, `{"valid":%t}`, mode != "invalid")
				case "POST /v1/rules":
					writes++
					var in map[string]any
					if json.NewDecoder(r.Body).Decode(&in) != nil || in["enabled"] != false || in["request_id"] != "room-key" {
						t.Error("unsafe creation")
					}
					raw, _ := json.Marshal(in)
					if strings.Count(string(raw), `"source":"self"`) != 2 || !strings.Contains(string(raw), `"trigger_scope":{"device_ids":["sensor"]}`) {
						t.Error("unexpected source")
					}
					fmt.Fprint(w, `{"id":"draft"}`)
				case "GET /v1/rules/draft":
					b, _ := json.Marshal(body)
					if mode == "legacy" {
						b = []byte(strings.ReplaceAll(string(b), `"source":"self"`, `"source":"device","device_id":"sensor"`))
					}
					if mode == "wrong-source" {
						b = []byte(strings.Replace(string(b), `"source":"self"`, `"source":"device"`, 1))
					}
					w.Write(b)
				case "POST /v1/rules/draft/change-preview":
					device := "sensor"
					if mode == "wrong-preview" {
						device = "other"
					}
					fmt.Fprintf(w, `{"ruleId":"draft","scope":{"deviceIds":[%q],"deviceCount":1,"templateDeviceCount":0,"truncated":%t}}`, device, mode == "truncated")
				default:
					t.Error("unexpected request", r.Method, r.URL.Path)
					w.WriteHeader(400)
				}
			}))
			defer server.Close()
			existing := "draft"
			if mode == "create" || mode == "invalid" {
				existing = ""
			}
			id, e := roomAlarmEnsure(newClient(server.URL, "", "", time.Second), "room", "sensor", 31.5, "room-key", existing)
			if (mode == "create" || mode == "verify" || mode == "legacy") != (e == nil) || (e == nil && id != "draft") {
				t.Fatalf("unexpected result %q %+v", id, e)
			}
			if mode == "create" && writes != 1 || mode != "create" && writes != 0 {
				t.Fatal("unexpected write count", writes)
			}
		})
	}
}

func TestRoomAlarmNotify(t *testing.T) {
	body, e := roomAlarmWithPolicy("room", "sensor", 30, "policy")
	if e != nil {
		t.Fatal(e)
	}
	raw, _ := json.Marshal(body["definition"])
	var d map[string]any
	if json.Unmarshal(raw, &d) != nil || !roomAlarmDefinitionMatches(d, "sensor", 30, "policy") || roomAlarmDefinitionMatches(d, "sensor", 30, "other") || roomAlarmDefinitionMatches(d, "other", 30, "policy") {
		t.Fatal("notification binding mismatch")
	}
	d["alarm"].(map[string]any)["notify_use_default"] = true
	if roomAlarmDefinitionMatches(d, "sensor", 30, "policy") {
		t.Fatal("default notification accepted")
	}
}
