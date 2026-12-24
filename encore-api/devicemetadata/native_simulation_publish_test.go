package devicemetadata

import (
	"context"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
)

// Opt in only with an isolated anonymous MQTT fixture on loopback.
func TestSimulationPublishLoopback(t *testing.T) {
	addr := os.Getenv("TP_SIMULATOR_TEST_ADDR")
	if addr == "" {
		t.Skip("isolated MQTT fixture required")
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil || host != "127.0.0.1" {
		t.Fatal("expected isolated 127.0.0.1:port")
	}
	url := "tcp://" + addr
	t.Setenv("TP_SIMULATOR_MQTT_BROKER", url)
	t.Setenv("TP_SIMULATOR_TELEMETRY_TOPIC", "devices/telemetry")
	receiver := mqtt.NewClient(mqtt.NewClientOptions().AddBroker(url).SetClientID("gine31b-" + newID()).SetAutoReconnect(false))
	wait := func(tok mqtt.Token) {
		if !tok.WaitTimeout(5*time.Second) || tok.Error() != nil {
			t.Fatal("MQTT fixture did not acknowledge request")
		}
	}
	wait(receiver.Connect())
	defer receiver.Disconnect(100)
	messages := make(chan mqtt.Message, 4)
	wait(receiver.Subscribe("devices/#", 1, func(_ mqtt.Client, m mqtt.Message) {
		select {
		case messages <- m:
		default:
		}
	}))
	for _, tc := range []struct{ kind, topic, payload string }{
		{"telemetry", "devices/telemetry", `{"temperature":0}`},
		{"attribute", "devices/attributes/", `{"enabled":false}`},
		{"event", "devices/event/", `{"method":"test","params":{"count":0}}`},
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err := publishSimulation(ctx, tc.kind, "fixture", "", tc.payload)
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		select {
		case m := <-messages:
			if !strings.HasPrefix(m.Topic(), tc.topic) || string(m.Payload()) != tc.payload || m.Qos() != 1 || m.Retained() {
				t.Fatalf("unexpected %s delivery", tc.kind)
			}
			t.Logf("received %s QoS 1 with original payload", m.Topic())
		case <-time.After(5 * time.Second):
			t.Fatalf("missing %s", tc.kind)
		}
	}
}
