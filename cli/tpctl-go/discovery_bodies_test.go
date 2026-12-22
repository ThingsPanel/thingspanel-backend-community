package main

import (
	"encoding/json"
	"testing"
)

func TestDiscoveryBodyExamples(t *testing.T) {
	cs := commands()
	for name, body := range discoveryBodies {
		t.Run(name, func(t *testing.T) {
			cmd := cs.find(name)
			if cmd == nil {
				t.Fatal("example points to unregistered command")
			}
			var schema struct {
				Required []string `json:"required"`
			}
			if err := json.Unmarshal(body.schema, &schema); err != nil {
				t.Fatal(err)
			}
			var sample map[string]any
			if err := json.Unmarshal(body.example, &sample); err != nil {
				t.Fatal(err)
			}
			for _, key := range schema.Required {
				if _, ok := sample[key]; !ok {
					t.Errorf("missing required field %s", key)
				}
			}
		})
	}
}
