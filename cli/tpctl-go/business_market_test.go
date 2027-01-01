package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestMarketLifecycleBoundaries(t *testing.T) {
	ops := map[string]businessOp{}
	for _, op := range marketOps() {
		if op.Write != (op.Method != "GET") || strings.Contains(op.Path, "/runtime/") || strings.HasSuffix(op.Path, "/session") {
			t.Fatal(op.Name)
		}
		ops[op.Name] = op
	}
	for _, name := range []string{"plugin.uninstall", "plugin.disable", "algorithm.unbind", "algorithm.uninstall", "market.publish-template", "node-red.uninstall", "mcp.uninstall"} {
		if !ops[name].Destructive {
			t.Errorf("%s missing destructive flag", name)
		}
	}
	var body struct {
		KeepData bool `json:"keepData"`
	}
	if json.Unmarshal([]byte(ops["node-red.uninstall"].Example), &body) != nil || !body.KeepData {
		t.Fatal("Node-RED uninstall must retain data")
	}
	var b struct {
		Window int
		Output string `json:"output_key"`
	}
	if json.Unmarshal([]byte(ops["algorithm.bind"].Example), &b) != nil || !strings.HasPrefix(b.Output, "algo_") || b.Window < 3 || b.Window > 100 {
		t.Fatal("invalid algorithm binding")
	}
}
