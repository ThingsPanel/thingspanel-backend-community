package main

import (
	_ "embed"
	"encoding/json"
	"strings"
	"sync"
)

//go:generate python3 discovery_extra.py
//go:embed contracts.json
var contractJSON []byte

type contractSet struct {
	Operations map[string]struct {
		Body      map[string]any            `json:"body_schema"`
		Responses map[string]map[string]any `json:"response_schemas"`
	} `json:"operations"`
	Definitions map[string]any `json:"definitions"`
}

var readContracts = sync.OnceValue(func() map[string]contractSet {
	var sets map[string]contractSet
	if err := json.Unmarshal(contractJSON, &sets); err != nil {
		panic(err)
	}
	return sets
})

// Self-contained schema with only the referenced components, including cycles.
func (s contractSet) standalone(schema map[string]any) map[string]any {
	root := map[string]any{}
	defs := map[string]any{}
	var visit func(any)
	visit = func(v any) {
		switch x := v.(type) {
		case []any:
			for _, child := range x {
				visit(child)
			}
		case map[string]any:
			if ref, ok := x["$ref"].(string); ok {
				name := strings.TrimPrefix(ref, "#/components/schemas/")
				if _, exists := defs[name]; !exists {
					defs[name] = s.Definitions[name]
					visit(defs[name])
				}
			}
			for _, child := range x {
				visit(child)
			}
		}
	}
	for k, v := range schema {
		root[k] = v
		visit(v)
	}
	if len(defs) > 0 {
		root["components"] = map[string]any{"schemas": defs}
	}
	return root
}

func addContract(data map[string]any, name string) {
	for source, set := range readContracts() {
		op, ok := set.Operations[name]
		if !ok {
			continue
		}
		data["contract_source"] = source
		if op.Body != nil {
			data["body_schema"] = set.standalone(op.Body)
			data["body_schema_status"] = "openapi"
		}
		if len(op.Responses) > 0 {
			schemas := map[string]any{}
			for status, schema := range op.Responses {
				schemas[status] = set.standalone(schema)
			}
			data["response_schemas"] = schemas
		}
		return
	}
}
