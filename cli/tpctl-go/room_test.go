package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRoomSpecGuard(t *testing.T) {
	raw, _ := json.Marshal(roomExample)
	if _, e := parseRoom(raw); e != nil {
		t.Fatal(e)
	}
	for _, patch := range [][2]string{{"192.168.1.10", "8.8.8.8"}, {"502", "65536"}, {"unitId", "UnitId"}, {"room-a", "../a"}, {`"port":502`, `"port":502,"port":1`}, {`"highTemperature":30`, `"highTemperature":0`}} {
		if _, e := parseRoom([]byte(strings.Replace(string(raw), patch[0], patch[1], 1))); e == nil {
			t.Fatal(patch)
		}
	}
}
func TestRoomControlGates(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "room.json")
	raw, _ := json.Marshal(roomExample)
	if err := os.WriteFile(file, raw, 0600); err != nil {
		t.Fatal(err)
	}
	state := file + ".state.json"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Errorf("unexpected write %s", r.URL.Path)
		}
		switch r.URL.Path {
		case "/api/v1/user/tenant/id":
			w.Write([]byte(`{"code":200,"data":"t1"}`))
		case "/api/v2/thing-models":
			json.NewEncoder(w).Encode(roomObject{"total": 1, "items": []roomObject{{"name": roomExample.Name + " 物模型"}}})
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer srv.Close()
	t.Setenv("TPCTL_BASE_URL", srv.URL)
	t.Setenv("TPCTL_AUX_BASE_URL", srv.URL)
	t.Setenv("TPCTL_TOKEN", "local")
	t.Setenv("TPCTL_THINGSVIS_TOKEN", "vis")
	t.Setenv("TPCTL_TENANT", "")
	call := func(mode string, want int, extra ...string) string {
		t.Helper()
		var b bytes.Buffer
		code := run(append([]string{"room", mode, "--file", file}, extra...), &b, &b)
		if code != want || !json.Valid(b.Bytes()) {
			t.Fatalf("got %d %s", code, b.String())
		}
		return b.String()
	}
	t.Setenv("TPCTL_READ_ONLY", "1")
	call("apply", exitDenied, "--confirm")
	call("apply", 0, "--dry-run")
	t.Setenv("TPCTL_READ_ONLY", "0")
	call("apply", exitDenied)
	call("verify", exitInvalid)
	call("apply", exitConflict, "--confirm")
	if _, err := os.Stat(state); !os.IsNotExist(err) {
		t.Fatal("created state despite name conflict")
	}
	if err := os.WriteFile(state, []byte(`{"digest":"other","deviceId":"privateID"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(call("apply", exitInvalid, "--confirm"), "privateID") {
		t.Fatal("foreign state leaked")
	}
	if err := os.WriteFile(state+".lock", nil, 0600); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(call("apply", exitConflict, "--confirm"), "project_locked") {
		t.Fatal("lock ignored")
	}
}
func TestRoomFreshSamples(t *testing.T) {
	now := time.Now()
	v := 0.0
	var rows []roomReading
	for _, p := range roomPoints {
		rows = append(rows, roomReading{"d", p.key, &v, now})
	}
	last := roomSample(rows, "d", now, nil)
	if last == nil || roomSample(rows, "d", now, last) != nil || roomSample(rows, "d", now.Add(time.Minute), nil) != nil || roomSample(rows, "other", now, nil) != nil {
		t.Fatal("stale/foreign sample accepted or zero rejected")
	}
	for i := range rows {
		rows[i].Observed = now.Add(time.Second * 10)
		if i < 2 && roomSample(rows, "d", now.Add(time.Second*10), last) != nil {
			t.Fatal("partial refresh")
		}
	}
	if roomSample(rows, "d", now.Add(10*time.Second), last) == nil {
		t.Fatal("second cycle missing")
	}
}

// Lose the template response, resume from disk and require the original key.
func TestRoomResumeAfterTemplateFailure(t *testing.T) {
	var modelCreates int
	var attempts []string
	provider := roomProvider{ID: "p", Version: "1.0.2", SchemaDigest: "digest", Protocols: []string{"MODBUS_TCP"}, DeviceKinds: []string{"standalone"}}
	provider.ConfigurationSchema.Direction = "platform_to_device"
	spec := roomExample
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		send := func(v any) { json.NewEncoder(w).Encode(v) }
		switch r.URL.Path {
		case "/api/v1/user/tenant/id":
			send(roomObject{"code": 200, "data": "tenant"})
		case "/api/v2/thing-models":
			send(roomObject{"items": []any{}, "total": 0})
		case "/api/v2/connection-providers":
			send(roomObject{"data": roomObject{"items": []roomProvider{provider}}})
		case "/api/v2/thing-model-commands/create":
			modelCreates++
			send(roomObject{"modelID": "m"})
		case "/api/v2/thing-models/m":
			send(roomObject{"modelID": "m", "draftRevision": 1, "publishedRevision": 1, "draft": roomModel(spec.Name + " 物模型")})
		case "/api/v2/device-access-templates":
			attempts = append(attempts, r.Header.Get("Idempotency-Key"))
			if len(attempts) == 1 {
				w.WriteHeader(503)
				send(roomObject{"message": "unavailable"})
				return
			}
			send(roomObject{"data": roomObject{"id": "t"}})
		case "/api/v2/device-access-templates/t":
			send(roomObject{"data": roomObject{"id": "t", "name": spec.Name + " 接入模板", "configuration": roomObject{}}})
		default:
			t.Errorf("unexpected request beyond drift: %v", r.URL.Path)
		}
	}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "state")
	job := func() *roomJob {
		return &roomJob{spec: spec, path: path, c: newClient(srv.URL, "token", "", time.Second), apply: true}
	}
	a := job()
	if e := a.execute(); e == nil || a.stage != "template" {
		t.Fatal(a.stage, e)
	}
	b := job()
	if e := b.execute(); e == nil || b.stage != "template-check" {
		t.Fatal(b.stage, e)
	}
	if modelCreates != 1 || len(attempts) != 2 || attempts[0] == "" || attempts[0] != attempts[1] || b.state.Template != "t" {
		t.Fatal(modelCreates, attempts, b.state)
	}
}
