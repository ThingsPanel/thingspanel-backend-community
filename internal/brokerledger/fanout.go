package brokerledger

import (
	"os"
	"strings"
)

func FanoutEnabled() bool {
	return os.Getenv("TP_TELEMETRY_FANOUT") == "1" && os.Getenv("TP_TELEMETRY_PIPELINE") == "1" && strings.EqualFold(strings.TrimSpace(os.Getenv("GOTP_AUTOMATION_MODE")), "native")
}
