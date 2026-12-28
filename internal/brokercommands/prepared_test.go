package brokercommands

import (
	"encoding/json"
	"testing"
)

func TestPreparedCommandRejectsObsoleteRoutingField(t *testing.T) {
	var p PreparedCommand
	if err := json.Unmarshal([]byte("{\"mapping_version\":\"standard-v1\",\"encoded\":\"AQ==\"}"), &p); err != nil || len(p.Encoded) != 1 {
		t.Fatalf("current command: %v", err)
	}
	for _, value := range []string{"true", "false", "null"} {
		if err := json.Unmarshal([]byte("{\"legacy_telemetry_id\":"+value+"}"), &p); err == nil {
			t.Fatalf("accepted retired routing field with %s", value)
		}
	}
}
