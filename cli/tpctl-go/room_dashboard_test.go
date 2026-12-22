package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestRoomDashboard(t *testing.T) {
	var saved map[string]any
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if p == roomTemplates || p == roomTemplates+"/installed/compatible-devices" {
			if r.Header.Get("x-token") != "tenant" || r.Header.Get("Authorization") != "Bearer tenant" {
				t.Error("missing tenant identity")
			}
		} else if r.Header.Get("Authorization") != "Bearer vis" || r.Header.Get("x-token") != "" {
			t.Error("incorrect ThingsVis credentials")
		}
		switch r.Method + " " + p {
		case "GET " + roomTemplates:
			fmt.Fprint(w, `{"code":200,"data":{"list":[{"id":"installed","bundleKey":"modbus-room-monitor","status":"READY"}]}}`)
		case "GET " + roomTemplates + "/installed/compatible-devices":
			fmt.Fprint(w, `{"code":200,"data":{"bindings":[{"bindingKey":"station","devices":[{"id":"legacy"}]}]}}`)
		case "GET " + roomVis + "/projects":
			fmt.Fprint(w, `{"data":[{"id":"project","name":"市场看板"}]}`)
		case "POST " + roomVis + "/dashboards":
			fmt.Fprint(w, `{"id":"board"}`)
		case "PUT " + roomVis + "/dashboards/board":
			if err := json.NewDecoder(r.Body).Decode(&saved); err != nil {
				t.Error(err)
			}
			saved["id"] = "board"
			fmt.Fprint(w, `{"id":"board"}`)
		case "GET " + roomVis + "/dashboards/board":
			json.NewEncoder(w).Encode(saved)
		default:
			t.Error("unexpected request", p)
			w.WriteHeader(400)
		}
	}))
	defer s.Close()
	c := newClient(s.URL, "tenant", "", time.Second)
	t.Setenv("TPCTL_AUX_BASE_URL", s.URL)
	t.Setenv("TPCTL_THINGSVIS_TOKEN", "vis")
	if _, e := roomDashboardCreate(c, "installed", "native", "room"); e == nil {
		t.Fatal("explicit mismatch must stop")
	}
	id, e := roomDashboardCreate(c, "auto", "native", "room")
	if e != nil || id != "board" {
		t.Fatal(id, e)
	}
	if e := roomDashboardVerify(c, id, "native"); e != nil {
		t.Fatal(e)
	}
	if e := roomDashboardVerify(c, id, "wrong"); e == nil {
		t.Fatal("wrong device accepted")
	}
	if e := roomDashboardVerify(c, "../board", "native"); e == nil {
		t.Fatal("unsafe path accepted")
	}
	t.Setenv("TPCTL_AUX_BASE_URL", "https://unrelated.invalid")
	if _, e := roomDashboardCreate(c, "auto", "native", "room"); e == nil {
		t.Fatal("wrong origin accepted")
	}
}

func TestRoomDashboardInstalled(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-token") != "tenant" {
			t.Error("missing tenant")
		}
		switch r.Method + " " + r.URL.Path {
		case "GET " + roomTemplates + "/id/compatible-devices":
			fmt.Fprint(w, `{"code":200,"data":{"bindings":[{"bindingKey":"station","devices":[{"id":"legacy"}]}]}}`)
		case "POST " + roomTemplates + "/id/instances":
			if r.Header.Get("Authorization") != "Bearer vis" {
				t.Error("missing vis auth")
			}
			var body struct {
				DeviceBindings []struct{ BindingKey, LocalDeviceID string }
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil || len(body.DeviceBindings) != 1 || body.DeviceBindings[0].BindingKey != "station" || body.DeviceBindings[0].LocalDeviceID != "legacy" {
				t.Error("incorrect binding")
			}
			fmt.Fprint(w, `{"code":200,"data":{"dashboardId":"board"}}`)
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(400)
		}
	}))
	defer s.Close()
	t.Setenv("TPCTL_AUX_BASE_URL", s.URL)
	t.Setenv("TPCTL_THINGSVIS_TOKEN", "vis")
	id, e := roomDashboardCreate(newClient(s.URL, "tenant", "", time.Second), "id", "legacy", "room")
	if e != nil || id != "board" {
		t.Fatal(id, e)
	}
}
