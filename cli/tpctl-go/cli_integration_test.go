package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGatewayAndDottedNames(t *testing.T) {
	for _, tc := range []struct {
		args []string
		path string
	}{
		{[]string{"rules.list"}, "/v1/rules"},
		{[]string{"rules.list", "--gateway"}, "/automation-core/v1/rules"},
		{[]string{"--gateway", "device", "statistics"}, "/automation-core/api/v2/device-statistics"},
		{[]string{"--gateway", "device.get", "unit-1"}, "/api/v2/devices/unit-1"},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != tc.path {
				t.Errorf("got %s want %s", r.URL.Path, tc.path)
			}
			w.Write([]byte("{}"))
		}))
		code, out, _ := runCLI(append([]string{"--base-url", srv.URL}, tc.args...)...)
		srv.Close()
		if code != 0 {
			t.Fatal(tc.args, out)
		}
	}
	for _, args := range [][]string{{"device", "list", "--help"}, {"device.list", "-h"}, {"help", "device", "list"}} {
		code, out, _ := runCLI(args...)
		if code != 0 || !strings.Contains(out, "GET /api/v2/devices") {
			t.Fatal(args, out)
		}
	}
}

func TestProxyErrorsAndRedirectIsolation(t *testing.T) {
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("redirect followed") }))
	defer redirect.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/device" {
			http.Redirect(w, r, redirect.URL, 307)
			return
		}
		w.Write([]byte("<html>SPA</html>"))
	}))
	defer srv.Close()
	t.Setenv("TPCTL_BASE_URL", srv.URL)
	t.Setenv("TPCTL_TOKEN", "do-not-forward")
	if code, _, _ := runCLI("devices", "list"); code == 0 {
		t.Fatal("redirect accepted")
	}
	if code, out, _ := runCLI("rules", "list"); code != exitUnavailable || !json.Valid([]byte(out)) {
		t.Fatal(code, out)
	}
	if code, out, _ := runCLI("rules", "disable", "id", "--version", "1"); code != exitUnknownOutcome || !json.Valid([]byte(out)) {
		t.Fatal(code, out)
	}
}

func TestOfflineAllCommands(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("dry run sent request") }))
	defer srv.Close()
	t.Setenv("TPCTL_BASE_URL", srv.URL)
	t.Setenv("TPCTL_TOKEN", "never-print")
	cs := commands()
	for _, entry := range discoveryCatalog(cs) {
		t.Run(entry.Name, func(t *testing.T) {
			c := cs.find(entry.Name)
			d := discoveryDetails(entry, c, "schema")
			argv := d["argv_template"].([]string)
			if d["body_schema_status"] == "unavailable" {
				t.Fatal("missing input schema")
			}
			for i, v := range argv {
				switch v {
				case "{currentVersion}":
					argv[i] = "1"
				case "etag.txt":
					argv[i] = writeTemp(t, `"1"`)
				case "image.png":
					argv[i] = writeTemp(t, "image")
				case "request.json", "samples.json":
					example, ok := d["example_body"].(json.RawMessage)
					if !ok || !json.Valid(example) {
						t.Fatal("missing example")
					}
					argv[i] = writeTemp(t, string(example))
				}
			}
			code, out, _ := runCLI(append([]string{"--dry-run"}, argv...)...)
			if code != 0 || !strings.Contains(out, `"sent": false`) || strings.Contains(out, "never-print") {
				t.Fatal(code, out)
			}
		})
	}
	code, out, _ := runCLI("device", "create", "--idempotency-key", "example-key", "--file", writeTemp(t, `{"name":"never-print"}`), "--dry-run")
	if code != exitInvalid || !strings.Contains(out, "deviceKind") || strings.Contains(out, "never-print") {
		t.Fatal(code, out)
	}
}

func TestWriteGuard(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("unexpected request") }))
	defer srv.Close()
	t.Setenv("TPCTL_BASE_URL", srv.URL)
	if code, _, _ := runCLI("rules", "delete", "id", "--token", "--dry-run"); code != exitUsage {
		t.Fatal(code)
	}
	t.Setenv("TPCTL_READ_ONLY", "1")
	for _, args := range [][]string{{"rules", "delete", "id"}, {"devices", "delete", "id"}, {"device.execute", "id"}, {"automations", "switch", "id"}} {
		if code, _, _ := runCLI(args...); code != exitDenied {
			t.Fatal(args, code)
		}
	}
	if code, _, _ := runCLI("rules", "delete", "id", "--dry-run"); code != 0 {
		t.Fatal(code)
	}
}

func TestCommunityMacGateway(t *testing.T) {
	t.Setenv("TPCTL_GATEWAY", "mac")
	paths := make(chan string, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths <- r.URL.Path
		w.Write([]byte("{}"))
	}))
	defer srv.Close()
	for _, tc := range []struct{ name, path string }{{"device.statistics", "/api/v2/device-statistics"}, {"rules.list", "/automation-core/v1/rules"}} {
		code, out, _ := runCLI("--base-url", srv.URL, tc.name)
		if code != 0 || len(paths) != 1 || <-paths != tc.path {
			t.Fatal(tc.name, code, out)
		}
		code, out, _ = runCLI("--base-url", srv.URL, "--dry-run", tc.name)
		if code != 0 || !strings.Contains(out, tc.path) || len(paths) != 0 {
			t.Fatal(out)
		}
	}
	code, out, err := runCLI("--base-url", srv.URL, "notifications.groups")
	if code != exitUnavailable || !strings.Contains(out+err, "service_unavailable") || len(paths) != 0 {
		t.Fatal(code, out, err)
	}
}
