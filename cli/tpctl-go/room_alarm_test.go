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
	for _, mode := range []string{"create", "verify", "invalid", "enabled", "event-source", "self", "extra-target", "wrong-preview", "truncated"} {
		t.Run(mode, func(t *testing.T) {
			body, _ := roomAlarm("room", "sensor", 31.5)
			body["id"] = "draft"
			if mode == "enabled" {
				body["enabled"] = true
			}
			def := body["definition"].(map[string]any)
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
					if strings.Count(string(raw), `"device_id":"sensor"`) != 2 || strings.Contains(string(raw), "self") {
						t.Error("unexpected source")
					}
					fmt.Fprint(w, `{"id":"draft"}`)
				case "GET /v1/rules/draft":
					b, _ := json.Marshal(body)
					if mode == "self" {
						b = []byte(strings.Replace(string(b), `"source":"device"`, `"source":"self"`, 1))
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
			if (mode == "create" || mode == "verify") != (e == nil) || (e == nil && id != "draft") {
				t.Fatalf("unexpected result %q %+v", id, e)
			}
			if mode == "create" && writes != 1 || mode != "create" && writes != 0 {
				t.Fatal("unexpected write count", writes)
			}
		})
	}
}
