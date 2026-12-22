package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestRoomSourcePair(t *testing.T) {
	for _, scenario := range []string{"pair", "foreign", "active", "duplicate", "wrong-rule", "missing-clear"} {
		t.Run(scenario, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" {
					t.Error("must be read only")
				}
				enc := json.NewEncoder(w)
				if r.URL.Path == "/v1/alarms/e" {
					state := "cleared"
					if scenario == "active" {
						state = "active"
					}
					subject := "d"
					if scenario == "foreign" {
						subject = "x"
					}
					enc.Encode(roomObject{"id": "e", "policy_id": "p", "subject_id": subject, "state": state})
					return
				}
				if r.URL.Path != "/v1/alarms/e/transitions" {
					t.Error("unexpected path")
				}
				var rows []roomObject
				for i, k := range []string{"qualified", "clear"} {
					if scenario == "missing-clear" && i == 1 {
						break
					}
					rule := "p"
					if i == 1 && scenario == "wrong-rule" {
						rule = "x"
					}
					evidence, _ := json.Marshal(roomObject{"notification": roomObject{"ruleId": rule, "deviceId": "d"}})
					rows = append(rows, roomObject{"seq": i + 1, "id": k, "kind": k, "created_at": "2026-01-01T01:01:01Z", "evidence": string(evidence)})
				}
				if scenario == "duplicate" {
					rows = append(rows, rows[1])
				}
				enc.Encode(roomObject{"transitions": rows})
			}))
			defer srv.Close()
			pair, e := roomNotificationEvents(newClient(srv.URL, "", "", time.Second), "p", "d", "e")
			if (e == nil) != (scenario == "pair") || e == nil && len(pair) != 2 {
				t.Fatal(pair, e)
			}
		})
	}
}

func TestRoomReceiptCorrelation(t *testing.T) {
	for _, status := range []string{"blocked", "accepted", "absent", "foreign"} {
		t.Run(status, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/v2/notifications" || r.URL.Query().Get("sourceId") != "event" {
					t.Error("wrong source")
				}
				data := roomObject{"sourceEventId": "event", "actionId": "alarm:trans:notify", "intakeStatus": "ready", "deliveries": []any{roomObject{"dispatchStatus": "accepted", "deliveryStatus": "unsupported", "attemptCount": 2, "recipient": "forbidden"}}}
				if status == "foreign" {
					data["actionId"] = "other"
				}
				if status == "blocked" {
					data["intakeStatus"] = "blocked"
					data["deliveries"] = []any{}
				}
				rows := []roomObject{data}
				if status == "absent" {
					rows = nil
				}
				json.NewEncoder(w).Encode(roomObject{"code": 200, "data": roomObject{"total": len(rows), "items": rows}})
			}))
			defer srv.Close()
			ev := roomNotificationEvent{ID: "trans", Reason: "queued", EventID: "event"}
			err := ev.resolveReceipt(newClient(srv.URL, "", "", time.Second))
			if (err != nil) != (status == "foreign") || (ev.Receipt == nil) != (status == "absent" || status == "foreign") {
				t.Fatal(status, err, ev)
			}
			b, _ := json.Marshal(ev)
			if strings.Contains(string(b), "forbidden") {
				t.Fatal("contact leaked")
			}
			if status == "accepted" && ev.Receipt.Deliveries[0].Delivery != "unsupported" {
				t.Fatal("acceptance is not delivery")
			}
		})
	}
}
