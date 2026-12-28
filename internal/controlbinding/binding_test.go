package controlbinding

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestExplicitControlOnly(t *testing.T) {
	x := Item{"power", "state", "relay", "Boolean", "mqtt", "telemetry/control"}
	b := Bindings{1, "device", "config", "template", []Item{x}}
	f := []Field{{"state", "R", "Boolean"}, {"relay", "W", "Boolean"}}
	if b.Validate("device", "config", "template", f) != nil {
		t.Fatal("valid declaration rejected")
	}
	for _, bad := range []Field{{"relay", "R", "Boolean"}, {"relay", "", "Boolean"}, {"relay", "W", "String"}, {"other", "RW", "Boolean"}} {
		if b.Validate("device", "config", "template", []Field{f[0], bad}) == nil {
			t.Fatal("invalid target accepted", bad)
		}
	}
	for _, bad := range []string{"other", "readOnly", "topic/#"} {
		y := x
		y.TargetIdentifier = bad
		b.Items = []Item{y}
		if b.Validate("device", "config", "template", f) == nil {
			t.Fatal(bad)
		}
	}
	b.Items = []Item{x, x}
	if b.Validate("device", "config", "template", f) == nil {
		t.Fatal("ambiguous")
	}
	b.Items = []Item{x}
	if b.Validate("device", "changed", "template", f) == nil || b.Validate("device", "config", "template", append(f, f[0])) == nil {
		t.Fatal("invalid scope")
	}
	doc := Document{"r", b}
	raw, _ := json.Marshal(doc)
	var copy Document
	if Decode(raw, &copy) != nil {
		t.Fatal("valid document")
	}
	if Decode([]byte(strings.Replace(string(raw), `"id":`, `"script":"x","id":`, 1)), &copy) == nil {
		t.Fatal("extra field")
	}
	for _, s := range []string{`{"revision":"r","controlId":"power","value":null}`, `{"revision":"r","controlId":"power","value":1}`, `{"revision":"r","controlId":"power","Value":false}`, `{"revision":"r","controlId":"power","value":true,"value":false}`, `{"revision":"r","controlId":"power","value":true,"topic":"override"}`} {
		if Decode([]byte(s), &Execution{}) == nil {
			t.Fatal(s)
		}
	}
	var req Execution
	if Decode([]byte(`{"revision":"r","controlId":"power","value":false}`), &req) != nil {
		t.Fatal("false")
	}
	if p, err := doc.Payload(req); err != nil || string(p) != `{"relay":false}` {
		t.Fatal("unexpected wire shape")
	}
	req.ControlID = "state"
	if _, err := doc.Payload(req); err == nil {
		t.Fatal("implicit write accepted")
	}
}
