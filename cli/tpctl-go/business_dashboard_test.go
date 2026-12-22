package main

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestDashboardWorkflowContracts(t *testing.T) {
	ops := map[string]businessOp{}
	for _, op := range dashboardOps() {
		if _, dup := ops[op.Name]; dup {
			t.Fatal("duplicate", op.Name)
		}
		ops[op.Name] = op
		for _, key := range op.Query {
			if strings.Contains(strings.ToLower(key), "token") {
				t.Fatal("credential in URL", op.Name)
			}
		}
		if op.Write != (op.Method != "GET" && op.Name != "dashboard-market.analyze") {
			t.Fatal("wrong side effect", op.Name)
		}
		if op.Example != "" {
			var body map[string]any
			if err := json.Unmarshal([]byte(op.Example), &body); err != nil {
				t.Fatal(op.Name, err)
			}
			for _, k := range op.Required {
				if body[k] == nil {
					t.Fatal(op.Name, k)
				}
			}
		}
	}
	if !slices.Contains(ops["dashboard-market.list"].Query, "page_size") || !slices.Contains(ops["dashboard-template.list"].Query, "pageSize") {
		t.Fatal("different market and local pagination keys required")
	}
	instance := ops["dashboard-template.instantiate"]
	if instance.Path != "/api/v1/device/dashboard-templates/:id/instances" {
		t.Fatal(instance)
	}
	var request struct {
		DeviceBindings []struct{ BindingKey, LocalDeviceID string }
	}
	if err := json.Unmarshal([]byte(instance.Example), &request); err != nil || len(request.DeviceBindings) != 1 || request.DeviceBindings[0].BindingKey == "" || request.DeviceBindings[0].LocalDeviceID == "" {
		t.Fatal("invalid device binding")
	}
	for _, name := range []string{"dashboard.remove-menu", "dashboard-market.compensate", "board.delete"} {
		if !ops[name].Destructive {
			t.Fatal(name)
		}
	}
}
