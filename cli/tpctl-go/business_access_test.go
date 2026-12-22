package main

import (
	"encoding/json"
	"testing"
)

func TestAccessAssociations(t *testing.T) {
	ops := map[string]businessOp{}
	for _, op := range accessOps() {
		ops[op.Name] = op
	}
	for _, tc := range []struct{ prefix, action, path, id, ids string }{
		{"user", "roles", "/api/v1/casbin/user", "user_id", "roles_ids"},
		{"role", "permissions", "/api/v1/casbin/function", "role_id", "functions_ids"},
	} {
		read := ops[tc.prefix+"."+tc.action]
		if read.Method != "GET" || read.Path != tc.path || read.Write || len(read.Query) != 1 || read.Query[0] != tc.id {
			t.Errorf("invalid query for %s", tc.action)
		}
		for action, method := range map[string]string{"add": "POST", "replace": "PUT", "clear": "DELETE"} {
			op := ops[tc.prefix+"."+action+"-"+tc.action]
			path := tc.path
			if method == "DELETE" {
				path += "/:id"
			}
			if op.Method != method || op.Path != path || !op.Write || (action != "add" && !op.Destructive) {
				t.Errorf("incorrect association operation %s %s", tc.prefix, action)
			}
			if method == "DELETE" {
				continue
			}
			var body map[string]json.RawMessage
			if json.Unmarshal([]byte(op.Example), &body) != nil || body[tc.id] == nil || body[tc.ids] == nil {
				t.Errorf("%s lacks association identifiers", op.Name)
			}
		}
	}
}
