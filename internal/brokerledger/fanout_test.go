package brokerledger

import "testing"

func TestFanoutDefaults(t *testing.T) {
	t.Setenv("TP_TELEMETRY_PIPELINE", "")
	t.Setenv("TP_TELEMETRY_FANOUT", "")
	if !FanoutEnabled() {
		t.Fatal("native default disabled")
	}
	t.Setenv("TP_TELEMETRY_PIPELINE", "0")
	if FanoutEnabled() {
		t.Fatal("disabled pipeline allowed fanout")
	}
	t.Setenv("TP_TELEMETRY_PIPELINE", "1")
	t.Setenv("TP_TELEMETRY_FANOUT", "false")
	if FanoutEnabled() {
		t.Fatal("ignored opt-out")
	}
}
