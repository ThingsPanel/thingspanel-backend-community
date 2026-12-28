package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"
	"project/internal/automationbridge"
	"project/internal/brokercommands"
	"project/internal/service"
)

// Only the remote rule owner is simulated. MQTT, the ingress ledger, native
// command admission, dispatch and device receipts use the integration stack.
// The process freezes its upstream URL on the first successful initialization.
var nativeOwnerFixture = sync.OnceValue(func() *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tenant, err := automationbridge.Authenticate(r)
		if err != nil || tenant != nativeE2ETenant || r.Method != http.MethodPost {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		var events []automationbridge.Uplink
		decoder := json.NewDecoder(r.Body)
		switch r.URL.Path {
		case "/internal/automation/uplink":
			events = make([]automationbridge.Uplink, 1)
			err = decoder.Decode(&events[0])
		case "/internal/automation/telemetry-batch":
			err = decoder.Decode(&events)
		default:
			http.NotFound(w, r)
			return
		}
		if err != nil || len(events) == 0 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		for _, e := range events {
			value := fixturePower(e)
			if value == 0 || e.DeviceID != nativeE2EDevice {
				continue
			}
			if e.MessageID == "" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_, err := service.SubmitNativeAutomationCommand(r.Context(), service.NativeCommand{
				TenantID: tenant, DeploymentID: automationbridge.Deployment(), DeviceID: e.DeviceID,
				Kind: "command", Identifier: "setPower", Value: fmt.Sprintf("{\"value\":%d}", value),
				Key: e.MessageID, Scope: e.Class, Generation: 1,
			})
			if err != nil {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"class": events[0].Class, "accepted": len(events), "messages": len(events)})
	}))
})

func fixturePower(e automationbridge.Uplink) int {
	var values, params map[string]any
	if json.Unmarshal([]byte(e.Values), &values) != nil {
		return 0
	}
	switch e.Class {
	case "telemetry":
		if values["temperature"] == 22.4 {
			return 99
		}
	case "attribute":
		if values["humidity"] == float64(72) {
			return 77
		}
	case "event":
		if values["identify"] == "alarm" && json.Unmarshal([]byte(e.Params), &params) == nil && params["state"] == "on" {
			return 99
		}
	}
	return 0
}

func configureNativeOwnerFixture(t *testing.T) {
	t.Helper()
	t.Setenv("GOTP_AUTOMATION_MODE", "native")
	t.Setenv("GOTP_AUTOMATION_BASE_URL", nativeOwnerFixture().URL)
	t.Setenv("GOTP_AUTOMATION_TOKEN", strings.Repeat("t", 32))
	t.Setenv("GOTP_AUTOMATION_DEPLOYMENT_ID", "broker-fixture")
	// The receipt assertions below exercise individual effects, not fanout.
	t.Setenv("TP_TELEMETRY_FANOUT", "0")
}

func waitNativeOwnerCommand(t *testing.T, db *gorm.DB, class string) brokercommands.Row {
	t.Helper()
	var row brokercommands.Row
	waitNativeE2E(t, 10*time.Second, class+" durable command", func() bool {
		return db.Where("tenant_id=? AND device_id=? AND intent=? AND convert_from(canonical_request,'UTF8')::jsonb->>'Scope'=?",
			nativeE2ETenant, nativeE2EDevice, "native_automation.command", class).Take(&row).Error == nil
	})
	var prepared brokercommands.PreparedCommand
	if json.Unmarshal(row.Payload, &prepared) != nil || prepared.NativeAutomation == nil ||
		prepared.NativeAutomation.DeploymentID != "broker-fixture" || prepared.NativeAutomation.Generation != 1 ||
		prepared.NativeAutomation.Scope == "" || row.CallerID != "native-automation:broker-fixture" {
		t.Fatalf("invalid native authorization for %s", class)
	}
	return row
}
