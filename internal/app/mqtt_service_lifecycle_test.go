package app

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"project/internal/adapter/mqttadapter"
	"project/internal/uplink"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/sirupsen/logrus"
)

type lifecycleMQTTClient struct {
	mqtt.Client
	disconnects atomic.Int32
}

func (c *lifecycleMQTTClient) Disconnect(uint)   { c.disconnects.Add(1) }
func (c *lifecycleMQTTClient) IsConnected() bool { return true }

func connectLifecycleAdapter(s *MQTTService, ctx context.Context) error {
	return s.connectAdapter(ctx, func(*mqttadapter.Adapter) error { return nil })
}
func connectLifecycleClient(config mqttadapter.MQTTConfig, client mqtt.Client) (mqtt.Client, error) {
	if !config.ManualAck || config.BeforeConnect == nil {
		return nil, errors.New("missing reliable ingress handshake")
	}
	return client, config.BeforeConnect(client)
}
func lifecycleService() *MQTTService {
	return &MQTTService{
		app: &Application{
			Logger:        logrus.New(),
			uplinkService: &UplinkServiceWrapper{bus: uplink.NewBus(uplink.BusConfig{BufferSize: 1}, logrus.New())},
		},
	}
}

func resetGlobalAdapter() {
	globalMQTTAdapterMu.Lock()
	globalMQTTAdapter = nil
	globalMQTTAdapterMu.Unlock()
}

func TestMQTTServiceSubscriptionFailureDisconnectsAndDoesNotPublishAdapter(t *testing.T) {
	resetGlobalAdapter()
	client := &lifecycleMQTTClient{}
	service := lifecycleService()
	service.starting = true
	service.clientFactory = func(_ context.Context, config mqttadapter.MQTTConfig, _ *logrus.Logger) (mqtt.Client, error) {
		return connectLifecycleClient(config, client)
	}
	service.subscribe = func(context.Context, *mqttadapter.Adapter, mqtt.Client) error {
		return errors.New("subscription rejected")
	}

	err := connectLifecycleAdapter(service, context.Background())
	if err == nil {
		t.Fatal("expected subscription error")
	}
	if got := client.disconnects.Load(); got != 1 {
		t.Fatalf("disconnect count = %d, want 1", got)
	}
	if got := GetGlobalMQTTAdapter(); got != nil {
		t.Fatalf("global adapter published after failed startup: %p", got)
	}
}

func TestMQTTServiceReconnectCallbackResubscribesAfterAdapterIsReady(t *testing.T) {
	resetGlobalAdapter()
	client := &lifecycleMQTTClient{}
	service := lifecycleService()
	service.starting = true
	var onConnect func(mqtt.Client)
	service.clientFactory = func(_ context.Context, config mqttadapter.MQTTConfig, _ *logrus.Logger) (mqtt.Client, error) {
		onConnect = config.OnConnectCallback
		return connectLifecycleClient(config, client)
	}
	var subscriptions atomic.Int32
	service.subscribe = func(ctx context.Context, _ *mqttadapter.Adapter, _ mqtt.Client) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		subscriptions.Add(1)
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := connectLifecycleAdapter(service, ctx); err != nil {
		t.Fatalf("initialize adapter: %v", err)
	}
	if onConnect == nil {
		t.Fatal("connect callback was not configured")
	}
	if got := subscriptions.Load(); got != 1 {
		t.Fatalf("initial subscription count = %d, want 1", got)
	}
	onConnect(client)
	if got := subscriptions.Load(); got != 2 {
		t.Fatalf("subscription count after reconnect = %d, want 2", got)
	}

	service.initialized = true
	if err := service.Stop(); err != nil {
		t.Fatalf("stop service: %v", err)
	}
	if got := client.disconnects.Load(); got != 1 {
		t.Fatalf("disconnect count after Stop = %d, want 1", got)
	}
	if got := GetGlobalMQTTAdapter(); got != nil {
		t.Fatalf("global adapter retained after Stop: %p", got)
	}
}

func TestMQTTServiceStopCancelsConcurrentStartup(t *testing.T) {
	resetGlobalAdapter()
	service := lifecycleService()
	factoryStarted := make(chan struct{})
	service.clientFactory = func(ctx context.Context, _ mqttadapter.MQTTConfig, _ *logrus.Logger) (mqtt.Client, error) {
		close(factoryStarted)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	service.subscribe = func(context.Context, *mqttadapter.Adapter, mqtt.Client) error { return nil }

	startResult := make(chan error, 1)
	go func() {
		// The factory is entered after StartContext publishes
		// its cancel function, so Stop must be able to interrupt it.
		startResult <- service.StartContext(context.Background())
	}()
	select {
	case <-factoryStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("service did not enter its cancellable client factory")
	}
	if err := service.Stop(); err != nil {
		t.Fatalf("stop service during startup: %v", err)
	}
	select {
	case err := <-startResult:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("startup error = %v, want context canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("startup did not return after Stop canceled it")
	}
	if got := GetGlobalMQTTAdapter(); got != nil {
		t.Fatalf("global adapter retained after canceled startup: %p", got)
	}
}

func (c *lifecycleMQTTClient) IsConnectionOpen() bool { return c.disconnects.Load() == 0 }

func TestMQTTServiceRecoversSubscriptionWithoutAnotherDisconnect(t *testing.T) {
	resetGlobalAdapter()
	defer resetGlobalAdapter()
	service := lifecycleService()
	service.starting = true
	client := &lifecycleMQTTClient{}
	var reconnect func(mqtt.Client)
	service.clientFactory = func(_ context.Context, c mqttadapter.MQTTConfig, _ *logrus.Logger) (mqtt.Client, error) {
		reconnect = c.OnConnectCallback
		return connectLifecycleClient(c, client)
	}
	var attempts atomic.Int32
	service.subscribe = func(context.Context, *mqttadapter.Adapter, mqtt.Client) error {
		if attempts.Add(1) == 2 {
			return errors.New("temporary rejection")
		}
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := connectLifecycleAdapter(service, ctx); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { reconnect(client); close(done) }()
	deadline := time.Now().Add(800 * time.Millisecond)
	for GetGlobalMQTTAdapter().Connected() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if GetGlobalMQTTAdapter().Connected() {
		t.Fatal("failed subscription was green")
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("did not retry")
	}
	if attempts.Load() != 3 || !GetGlobalMQTTAdapter().Connected() {
		t.Fatal("subscription did not recover")
	}
}
