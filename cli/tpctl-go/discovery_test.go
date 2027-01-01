package main

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestDiscoveryRegistry(t *testing.T) {
	cs := commands()
	seen := map[string]bool{}
	for _, e := range discoveryCatalog(cs) {
		k := e.Method + " " + e.Path
		if seen[k] && e.Name != "rules.enable" && e.Name != "rules.disable" {
			t.Fatal("duplicate", k)
		}
		seen[k] = true
		c := cs.find(e.Name)
		if e.Legacy != (c.communityAPI && c.business == nil) || e.SideEffect != c.sideEffect {
			t.Fatal(e)
		}
		d := discoveryDetails(e, c, "schema")
		if _, err := json.Marshal(d); err != nil {
			t.Fatal(e, err)
		}
		g := globalFlags{}
		argv, code := parseGlobals(d["argv_template"].([]string), &g, &bytes.Buffer{})
		if code != 0 {
			t.Fatal(e)
		}
		cmd, rest, err := pickCommand(cs, argv)
		if err != nil || cmd.name != e.Name {
			t.Fatal(e, err)
		}
		in, err := parseCommandFlags(cmd, rest, &g)
		if err != nil || len(in.args) != len(c.args) {
			t.Fatal(e, err)
		}
	}
	for _, c := range cs {
		if !seen[c.method+" "+c.path] {
			t.Fatal(c.name)
		}
	}
}
func TestDiscoveryOffline(t *testing.T) {
	for _, tt := range []struct {
		args   []string
		want   string
		status int
	}{
		{[]string{"search", "设备离线", "--json"}, "device.diagnostics", 0},
		{[]string{"schema", "native-devices.create"}, "deviceParameters", 0},
		{[]string{"schema", "device", "update"}, "--if-match-file", 0},
		{[]string{"examples", "device.create"}, "unitId", 0},
		{[]string{"schema", "devices.list"}, `"legacy":true`, 0},
		{[]string{"schema", "rules.enable"}, `"name":"rules.enable"`, 0},
		{[]string{"schema", "unknown"}, "usage", 2},
	} {
		var out, stderr bytes.Buffer
		code, handled := runDiscovery(tt.args, &out, &stderr)
		if !handled || code != tt.status || !json.Valid(out.Bytes()) || !bytes.Contains(out.Bytes(), []byte(tt.want)) {
			t.Fatal(tt, out.String(), stderr.String())
		}
	}
}
