package mqttadapter

import (
	"context"
	"errors"
	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/spf13/viper"
	bc "project/internal/brokercontract"
	"project/internal/brokermapper"
	"reflect"
	"testing"
)

func TestIngressProfileMustBeExplicitAndComplete(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	a := NewAdapter(nil, nil, nil)
	for _, profile := range []string{"", "legacy", "invalid"} {
		viper.Set("mqtt.input_profile", profile)
		if a.ConfigureIngressFromConfig() == nil || a.SubscribeAllContext(context.Background(), nil) == nil {
			t.Fatalf("accepted profile %q", profile)
		}
	}
	viper.Set("mqtt.input_profile", "ingress_v1")
	if e := a.ConfigureIngressFromConfig(); e == nil {
		t.Fatal("accepted untrusted broker")
	}
	viper.Set("mqtt.broker_cell", "c")
	viper.Set("mqtt.broker_instance", "i")
	a.mapperRepo = brokermapper.NewRepository(nil) // built-in standard snapshot needs no database
	if e := a.ConfigureIngressFromConfig(); e != nil {
		t.Fatal(e)
	}
	viper.Set("mqtt.retained_profile", "wire-retained")
	if e := a.ConfigureIngressFromConfig(); e == nil {
		t.Fatal("uncertified wire retained")
	}
	if a.SubscribeAllContext(context.Background(), nil) == nil {
		t.Fatal("failed configuration left subscriptions enabled")
	}
}
func TestPlatformRetainedClearHasNoBusinessEffect(t *testing.T) {
	a := NewAdapter(nil, nil, nil)
	a.inputProfile = "ingress_v1"
	a.retainedProfile = bc.RetainedPlatform
	topic, e := bc.IngressTopic("tenant", "device", []byte("devices/telemetry"))
	if e != nil {
		t.Fatal(e)
	}
	// Nil bus/cache/DB proves the empty clear takes no business path, even RAP=0.
	if e = a.HandleIngressMessage(topic, []byte{}, false); e != nil {
		t.Fatal(e)
	}
	a.retainedProfile = bc.RetainedLiveIngress
	if e = a.HandleIngressMessage(topic, nil, false); e == nil {
		t.Fatal("clear in live binding accepted")
	}
}
func TestIngressBusinessFamiliesAreExact(t *testing.T) {
	for _, tt := range []struct{ topic, kind, messageID string }{
		{"devices/telemetry", "telemetry", ""},
		{"devices/telemetry/temperature", "telemetry", "temperature"},
		{"devices/telemetry/num-1/temperature", "telemetry", "temperature"},
		{"devices/event/e1", "event", "e1"},
		{"gateway/attributes/a1", "gateway_attribute", "a1"},
		{"devices/command/response/c1", "command_response", "c1"},
		{"gateway/attributes/set/response/a1", "gateway_attribute_set_response", "a1"},
	} {
		k, messageID, e := classifyIngressTopic(tt.topic)
		if e != nil || k != tt.kind || messageID != tt.messageID {
			t.Fatalf("%s: kind=%s message_id=%s err=%v", tt.topic, k, messageID, e)
		}
	}
	for _, topic := range []string{"devices/command/a/b", "devices/status/a", "devices/event/", "devices/command/response/c1/extra", "$tp/state/v1/a/b"} {
		if _, _, e := classifyIngressTopic(topic); e == nil {
			t.Fatalf("unsafe family %s", topic)
		}
	}
	if err := validateCanonicalTopicScope("devices/telemetry/num-1/temperature", "num-1"); err != nil {
		t.Fatalf("matching authenticated device scope rejected: %v", err)
	}
	if err := validateCanonicalTopicScope("devices/telemetry/num-2/temperature", "num-1"); !errors.Is(err, bc.ErrUnauthorized) {
		t.Fatalf("cross-device canonical telemetry scope err=%v, want unauthorized", err)
	}
}

type ackBoundaryMessage struct{ acked int }

func (m *ackBoundaryMessage) Duplicate() bool   { return false }
func (m *ackBoundaryMessage) Qos() byte         { return 1 }
func (m *ackBoundaryMessage) Retained() bool    { return false }
func (m *ackBoundaryMessage) Topic() string     { return "$tp/ingress/v1/test" }
func (m *ackBoundaryMessage) MessageID() uint16 { return 1 }
func (m *ackBoundaryMessage) Payload() []byte   { return nil }
func (m *ackBoundaryMessage) Ack()              { m.acked++ }
func TestManualAckWaitsForAcceptedBoundary(t *testing.T) {
	a := NewAdapter(nil, nil, nil)
	m := &ackBoundaryMessage{}
	attempt := 0
	a.consumeTrustedMessage(m, func() error {
		attempt++
		if m.acked != 0 {
			t.Fatal("ack before successful acceptance")
		}
		if attempt == 1 {
			return errors.New("database unavailable")
		}
		return nil
	})
	if attempt != 2 || m.acked != 1 {
		t.Fatalf("attempt=%d ack=%d", attempt, m.acked)
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.SetContext(ctx)
	cancel()
	m = &ackBoundaryMessage{}
	a.consumeTrustedMessage(m, func() error { t.Fatal("cancelled callback dispatched"); return nil })
	if m.acked != 0 {
		t.Fatal("cancelled delivery acknowledged")
	}
}

type ingressSubscriptionRecorder struct {
	mqtt.Client
	topics []string
}

func (c *ingressSubscriptionRecorder) Subscribe(topic string, qos byte, handler mqtt.MessageHandler) mqtt.Token {
	if qos != 1 || handler == nil {
		panic("invalid ingress subscription")
	}
	c.topics = append(c.topics, topic)
	return completedToken{}
}
func TestIngressOnlySubscribesTrustedTopics(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	for _, prefix := range []string{"", "$share/workers/"} {
		viper.Set("mqtt.enable_shared_subscription", prefix != "")
		viper.Set("mqtt.shared_subscription_group", "workers")
		c := &ingressSubscriptionRecorder{}
		a := &Adapter{inputProfile: "ingress_v1"}
		if err := a.SubscribeAllContext(context.Background(), c); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(c.topics, []string{prefix + bc.IngressPrefix + "/#", prefix + bc.StatePrefix + "/#"}) {
			t.Fatal(c.topics)
		}
	}
}
