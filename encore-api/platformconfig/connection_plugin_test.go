package platformconfig

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestConnectionPluginRequirements(t *testing.T) {
	fields := loginRequirements([]byte(`{"code":200,"data":[{"type":"table","array":[{"label":"Site","type":"select","options":[{"value":"private"}],"validate":{"required":true}}]},{"label":"Account","type":"input","value":"private","default":"private"}]}`))
	b, err := json.Marshal(fields)
	if err != nil || len(fields) != 2 || fields[0].Label != "Site" || !fields[0].Required || fields[1].Type != "input" || strings.Contains(string(b), "private") {
		t.Fatalf("projection: %s %v", b, err)
	}
	for _, raw := range []string{
		`{"code":500,"data":[{"type":"input","label":"A"}]}`,
		`{"code":200,"data":[{"type":"input","label":"A"},{"type":"script","label":"B"}]}`,
		`{"code":200,"data":[{"type":"input","label":"x\ny"}]}`,
		`{"code":200,"data":[` + strings.Repeat(`{"label":"A","type":"input"},`, 64) + `{"label":"Z","type":"input"}]}`,
	} {
		if got := loginRequirements([]byte(raw)); len(got) != 0 {
			t.Fatal("invalid form exposed")
		}
	}
}

func TestConnectionPluginHostBinding(t *testing.T) {
	t.Setenv("TP_PLUGIN_HTTP_ENDPOINTS", `{"field":"fixture.invalid:9090"}`)
	if !approvedProtocolHost("field", "fixture.invalid:9090") || approvedProtocolHost("other", "fixture.invalid:9090") || approvedProtocolHost("field", "fixture.invalid:9091") {
		t.Fatal("host must match registered protocol exactly")
	}
}
