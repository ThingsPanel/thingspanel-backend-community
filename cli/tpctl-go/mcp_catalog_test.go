package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

// A manifest change must be reviewed before introducing operations or changing
// risk, transport or route semantics.
func TestManifestParity(t *testing.T) {
	cs := commands()
	covered := map[string]bool{}
	names := map[string]bool{}
	for _, c := range cs {
		if names[c.name] {
			t.Fatal("duplicate", c.name)
		}
		names[c.name] = true
		if c.legacy || strings.HasPrefix(c.name, "native-") {
			continue
		}
		op := c.mcp
		if op == nil {
			continue
		}
		covered[op.Tool] = true
		if op.Write != c.sideEffect || op.Match != c.requireIfMatch || len(c.args) != len(op.Params) {
			t.Errorf("%s mismatch: write=%v match=%v", c.name, op.Write, op.Match)
		}
		if !op.Enabled && !strings.HasPrefix(c.name, "northbound.") {
			t.Errorf("unexpected disabled operation %s", c.name)
		}
		if c.business != nil && op.Body != (c.business.Example != "") {
			t.Errorf("missing body %s", c.name)
		}
		for _, k := range op.Query {
			flag := k
			switch k {
			case "device_config_id":
				flag = "device-config"
			case "device_id":
				flag = "device"
			case "policy_id":
				flag = "policy"
			case "subject_id":
				flag = "subject"
			}
			if !slices.ContainsFunc(c.flags, func(f flagSpec) bool {
				return f.name == flag || (op.CLIName != "" && f.name == k) || (k == "pageSize" && f.name == "page-size")
			}) {
				t.Errorf("%s missing %s", c.name, k)
			}
		}
	}
	if len(covered) != len(mcpCatalog()) || len(covered) != 219 {
		t.Fatalf("mapped %d/%d", len(covered), len(mcpCatalog()))
	}
	for tool, name := range focusedTools {
		if cs.find(name) == nil {
			t.Error("missing focused mapping", tool)
		}
	}
}

func TestBusinessRequests(t *testing.T) {
	var requests int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.Header.Get("x-token") != "user-secret" {
			t.Error("missing user identity")
		}
		if r.URL.Path == "/api/v1/user" && r.URL.Query().Get("page_size") != "20" {
			t.Error("pagination")
		}
		if r.URL.Path == "/api/v1/device/dashboard-templates/abc/instances" {
			if r.Header.Get("Authorization") != "Bearer vis-secret" {
				t.Error("missing dashboard identity")
			}
		} else if r.Header.Get("Authorization") != "Bearer user-secret" || r.Header.Get("X-ThingsVis-Authorization") != "" {
			t.Error("cross-service token leak")
		}
		if r.URL.Path == "/api/v1/plugin/installs" {
			if r.Header.Get("Idempotency-Key") != "install-001" {
				t.Error("installation key")
			}
			var b map[string]any
			json.NewDecoder(r.Body).Decode(&b)
			if b["plugin_id"] != "modbus" || b["request_id"] != nil {
				t.Error("wrong payload")
			}
		}
		io.WriteString(w, `{"code":200,"data":[{"private_key":"sensitive","msg":"user-secret","config":{"password":"sensitive"},"value":9876543210123456789}]}`)
	}))
	defer srv.Close()
	t.Setenv("TPCTL_BASE_URL", srv.URL)
	t.Setenv("TPCTL_TOKEN", "user-secret")
	t.Setenv("TPCTL_THINGSVIS_TOKEN", "vis-secret")
	t.Setenv("TPCTL_AUX_BASE_URL", "https://other.invalid")
	call := func(success bool, args ...string) {
		t.Helper()
		code, out, err := runCLI(args...)
		if (code == 0) != success || strings.Contains(out+err, "sensitive") || strings.Contains(out+err, "user-secret") || (success && !strings.Contains(out, "9876543210123456789")) {
			t.Fatal(args, code, out, err)
		}
	}
	file := writeTemp(t, `{"plugin_id":"modbus"}`)
	call(false, "plugin", "install", "--file", file)
	call(false, "user", "get", "logout")
	call(false, "role", "permissions")
	call(false, "user", "update", "--confirm", "--file", writeTemp(t, `{"id":"a","Password":"sensitive"}`))
	call(false, "node-red", "uninstall", "--confirm", "--file", writeTemp(t, `{"keepData":false}`))
	call(false, "plugin", "install", "--file", writeTemp(t, `{}`), "--confirm")
	call(false, "invoke", "community_role_delete", "abc")
	call(false, "invoke", "encore_rule_enable", "abc", "--confirm")
	call(false, "invoke", "encore_device_create", "--file", file, "--confirm")
	t.Setenv("THINGSPANEL_ENABLE_NORTHBOUND", "")
	call(false, "northbound", "connections")
	call(false, "invoke", "encore_northbound_connections")
	spec := commands().find("dashboard-template.instantiate")
	dash := []string{"dashboard-template", "instantiate", "abc", "--file", writeTemp(t, spec.business.Example), "--confirm"}
	call(false, dash...)
	if requests != 0 {
		t.Fatal("unexpected requests", requests)
	}
	t.Setenv("TPCTL_AUX_BASE_URL", srv.URL)
	call(true, dash...)
	call(true, "invoke", "community_plugin_install", "--file", file, "--idempotency-key", "install-001", "--confirm")
	call(true, "user", "list")
	if requests != 3 {
		t.Fatal(requests)
	}
}

func TestInvokeParity(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/automation-core/v1/rules":
			var b map[string]any
			json.NewDecoder(r.Body).Decode(&b)
			if b["request_id"] != "rule-key-01" || r.Header.Get("Idempotency-Key") != "" {
				t.Error("body key")
			}
		case "/api/v2/devices/sample/diagnostics":
			if r.URL.Query().Get("recentFailureLimit") != "3" {
				t.Error("missing filter")
			}
		case "/automation-core/v1/schedules":
			if r.Header.Get("Idempotency-Key") != "" {
				t.Error("unexpected key")
			}
		default:
			t.Error("unexpected route", r.URL.Path)
		}
		fmt.Fprint(w, `{"data":{}}`)
	}))
	defer srv.Close()
	t.Setenv("TPCTL_BASE_URL", srv.URL)
	for _, args := range [][]string{
		{"encore_rule_create", "--file", writeTemp(t, `{"name":"x","definition":{}}`), "--idempotency-key", "rule-key-01", "--confirm"},
		{"encore_device_diagnostics", "sample", "--recentFailureLimit", "3"},
		{"encore_schedule_create", "--file", writeTemp(t, `{"rule_id":"id","kind":"cron","enabled":false}`), "--confirm"},
	} {
		code, out, _ := runCLI(append([]string{"--gateway", "invoke"}, args...)...)
		if code != 0 {
			t.Error(args, code, out)
		}
	}
}

func TestMCPDocumentDoesNotAuthorizeItself(t *testing.T) {
	seen := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen++
		switch r.URL.Path {
		case "/api/v1/plugin/installs":
			if r.Method != "POST" {
				t.Error(r.Method)
			}
			var body map[string]any
			json.NewDecoder(r.Body).Decode(&body)
			if body["plugin_id"] != "modbus" || len(body) != 1 {
				t.Error("metadata leaked", body)
			}
		case "/api/v2/devices/sample":
			if r.Method != "PATCH" || r.Header.Get("If-Match") != `"v2"` || r.Header.Get("Idempotency-Key") != "update-001" {
				t.Error("write preconditions missing")
			}
		case "/api/v2/devices":
			if r.URL.Query().Get("pageSize") != "5" {
				t.Error("query")
			}
		default:
			t.Error("unexpected path", r.URL.Path)
		}
		fmt.Fprint(w, `{"code":200,"data":{}}`)
	}))
	defer srv.Close()
	t.Setenv("TPCTL_BASE_URL", srv.URL)
	check := func(want bool, name, doc string, flags ...string) {
		t.Helper()
		args := []string{"invoke", name, "--arguments", writeTemp(t, doc)}
		code, out, _ := runCLI(append(args, flags...)...)
		if (code == 0) != want {
			t.Fatal(name, code, out)
		}
	}
	const install = `{"body":{"plugin_id":"modbus"},"confirmed":true}`
	check(false, "community_plugin_install", install)
	check(false, "community_plugin_install", `{"confirmed":false,"body":{"plugin_id":"modbus"}}`, "--confirm")
	check(false, "community_user_get", `{"path_params":{"id":"refresh"}}`)
	check(false, "encore_device_list", `{"path_params":{},"query":{"tenant":"other"}}`)
	check(false, "encore_device_list", `{"base_url":"https://other.invalid"}`)
	check(false, "encore_device_list", `{"profile":"other"}`)
	check(false, "encore_device_list", `{"file_path":"local"}`)
	check(false, "encore_device_list", `{"confirmed":true,"confirmed":false}`)
	check(false, "encore_device_update", `{"path_params":{"deviceID":"sample"},"idempotency_key":"update-001","body":{}}`, "--confirm")
	check(false, "encore_device_update", `{"path_params":{"deviceID":"../a"},"idempotency_key":"update-001","if_match":"\"v2\"","body":{}}`, "--confirm")
	if seen != 0 {
		t.Fatal("request escaped", seen)
	}
	check(true, "community_plugin_install", install, "--confirm")
	check(true, "encore_device_list", `{"query":{"pageSize":5}}`)
	check(true, "encore_device_update", `{"path_params":{"deviceID":"sample"},"idempotency_key":"update-001","if_match":"\"v2\"","body":{"name":"new"}}`, "--confirm")
	if seen != 3 {
		t.Fatal("missing requests", seen)
	}
}

func TestEveryMCPToolResolvesToGuardedCommand(t *testing.T) {
	// Resolve via schema (including aliases). Parse without dispatch so the test
	// cannot touch a real database, device, or deployment.
	cs := commands()
	seen := map[string]bool{}
	for _, entry := range discoveryCatalog(cs) {
		for _, tool := range entry.MCPTools {
			if seen[tool] {
				continue
			}
			seen[tool] = true
			if tool == "encore_rule_enable" {
				for _, verb := range []string{"enable", "disable"} {
					c, _, err := invokeCommand(cs, []string{"invoke", tool, verb, "r1"})
					if err != nil || c.name != "rules."+verb || !c.confirm {
						t.Fatal(verb, err)
					}
				}
				continue
			}
			cmd, _, err := invokeCommand(cs, []string{"invoke", tool})
			if err != nil || cmd.name != entry.Name || cmd.confirm != (entry.SideEffect || cmd.downloadFile) {
				t.Fatalf("bad mapping %s %s: %v", tool, entry.Name, err)
			}
			if cmd.mcp != nil {
				if cmd.noIdempotency == cmd.mcp.Key {
					t.Fatal(tool, "idempotency mismatch")
				}
				if cmd.mcp.Key && cmd.headerOnlyKey != (cmd.mcp.Location == "header") {
					t.Fatal(tool, "wrong key location")
				}
			}
		}
	}
	if len(seen) != 380 {
		t.Fatal(len(seen))
	}
}

func TestDeviceDiagnosticBounds(t *testing.T) {
	for _, args := range [][]string{
		{"device", "diagnostics", "id", "--recentFailureLimit", "101"},
		{"device", "diagnostics", "id", "--from", "2026-12-01T00:00:00Z"},
		{"device", "diagnostics", "id", "--from", "2026-01-01T00:00:00Z", "--to", "2026-12-01T00:00:00Z"},
		{"device", "history", "id", "--to", "2026-12-01T00:00:00Z"},
	} {
		if code, _, _ := runCLI(append([]string{"--dry-run"}, args...)...); code == 0 {
			t.Fatal(args)
		}
	}
}

func TestCommunityBusinessTransport(t *testing.T) {
	count := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count++
		switch r.URL.Path {
		case "/api/v2/notification-contacts":
			if r.Header.Get("X-Notification-Binding-Version") != "2" || r.Header.Get("Idempotency-Key") != "contact-123" {
				t.Error("missing binding or key")
			}
		case "/api/v1/service/list":
			if r.URL.Query().Get("page") != "1" || r.URL.Query().Get("page_size") != "20" {
				t.Error("pagination")
			}
		case "/api/v1/telemetry/datas/statistic/batch":
			if !slices.Equal(r.URL.Query()["device_ids"], []string{"a", "b"}) {
				t.Error("batch scope")
			}
		case "/automation-core/api/v2/telemetry/message-count":
			if r.Header.Get("X-Notification-Binding-Version") != "" {
				t.Error("unexpected binding")
			}
		default:
			t.Error("unexpected route", r.URL.Path)
		}
		fmt.Fprint(w, `{"code":200,"data":{}}`)
	}))
	defer srv.Close()
	t.Setenv("TPCTL_BASE_URL", srv.URL)
	for _, tc := range []struct {
		tool, doc string
		write     bool
	}{
		{"encore_notify_contact_create", `{"body":{"name":"Duty","enabled":true},"idempotency_key":"contact-123"}`, true},
		{"community_service_list", "{}", false},
		{"community_records_batch_stats", `{"query":{"device_ids":["a","b"],"keys":["temperature","relay"],"time_type":"day","aggregate_method":"avg"}}`, false},
		{"encore_telemetry_count", "{}", false},
	} {
		args := []string{"--gateway", "invoke", tc.tool, "--arguments", writeTemp(t, tc.doc)}
		if tc.write {
			if code, _, _ := runCLI(args...); code == 0 {
				t.Fatal("missing confirmation")
			}
			args = append(args, "--confirm")
		}
		if code, out, err := runCLI(args...); code != 0 {
			t.Fatal(tc.tool, code, out, err)
		}
	}
	if count != 4 {
		t.Fatal(count)
	}
}
