package brokerledger

import (
	"os"
	"strings"
)

func defaultOn(key string) bool {
	value := strings.TrimSpace(os.Getenv(key))
	return value == "" || value == "1" || strings.EqualFold(value, "true")
}

func TelemetryPipelineEnabled() bool {
	return defaultOn("TP_TELEMETRY_PIPELINE")
}

func FanoutEnabled() bool {
	return defaultOn("TP_TELEMETRY_FANOUT") && TelemetryPipelineEnabled() && strings.EqualFold(strings.TrimSpace(os.Getenv("GOTP_AUTOMATION_MODE")), "native")
}
