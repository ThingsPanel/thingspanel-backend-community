package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	mqtt "github.com/eclipse/paho.mqtt.golang"
	nb "github.com/thingspanel/northbound-sdk-go"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

func main() {
	host := flag.String("host", "127.0.0.1", "listen host")
	port := flag.Int("port", 18085, "listen port")
	token := flag.String("token", os.Getenv("NB_PLUGIN_TOKEN"), "platform bearer token")
	flag.Parse()
	if strings.TrimSpace(*token) == "" {
		log.Fatal("missing platform token")
	}
	srv := http.Server{Addr: fmt.Sprintf("%s:%d", *host, *port), ReadHeaderTimeout: 5 * time.Second, Handler: nb.NewServer(newSink(), nb.ServerOptions{Token: *token})}
	log.Fatal(srv.ListenAndServe())
}

type config struct {
	Device   string `json:"deviceId"`
	Topic    string `json:"topic"`
	password string
}
type session struct {
	sync.Mutex
	config
	id     string
	client mqtt.Client
	closed bool
	idle   *time.Timer
}
type sink struct {
	sync.Mutex
	connections map[string]*session
	factory     func(*mqtt.ClientOptions) mqtt.Client
}

func newSink() *sink                       { return &sink{connections: make(map[string]*session), factory: mqtt.NewClient} }
func (*sink) Health(context.Context) error { return nil }
func (*sink) Describe() nb.Descriptor {
	return nb.Descriptor{ContractVersion: nb.ContractVersion, ID: "io.thingspanel.sink.ctwing", Version: "1.0.0", DisplayName: "中国电信 CTWing AEP", Description: "通过 MQTT TLS 向一个 AEP 设备上报物模型属性",
		Capabilities: nb.Capabilities{EventTypes: []string{"telemetry", "attribute"}, AckLevel: nb.AckDestinationAcked, Idempotency: "none", MaxBatchEvents: 1},
		Limits:       nb.Limits{MaxBatchEvents: 1, MaxInFlight: 1, MaxPayloadBytes: 65536},
		SecretFields: []string{"password"},
		ConfigSchema: json.RawMessage(`{"type":"object","required":["deviceId","topic"],"additionalProperties":false,"properties":{"deviceId":{"type":"string","title":"AEP 设备 ID"},"topic":{"type":"string","title":"数据上报 Topic"}}}`)}
}
func parse(raw json.RawMessage, secrets map[string]string) (config, error) {
	var c config
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&c) != nil || d.Decode(new(any)) != io.EOF || !valid(c.Device) || !valid(c.Topic) || strings.ContainsAny(c.Topic, "+#") {
		return config{}, errors.New("需要 AEP 设备 ID 和数据上报 Topic")
	}
	c.password = secrets["password"]
	if len(secrets) != 1 || !valid(c.password) {
		return config{}, errors.New("请在 secrets.password 填写设备特征串")
	}
	return c, nil
}
func valid(s string) bool {
	return strings.TrimSpace(s) != "" && strings.TrimSpace(s) == s && len(s) <= 65535 && !strings.ContainsAny(s, "\x00\r\n")
}
func (*sink) Validate(_ context.Context, r json.RawMessage, m map[string]string) nb.ValidationResult {
	if _, err := parse(r, m); err != nil {
		return nb.ValidationResult{Message: err.Error()}
	}
	return nb.ValidationResult{OK: true}
}

// Worker opens on every delivery. Keep one handle per unchanged connection.
func (s *sink) Open(ctx context.Context, r nb.OpenRequest) (nb.OpenResponse, error) {
	c, err := parse(r.Config, r.Secrets)
	if err != nil {
		return nb.OpenResponse{}, err
	}
	if r.ConnectionID == "" {
		return nb.OpenResponse{}, errors.New("missing connectionId")
	}
	s.Lock()
	defer s.Unlock()
	for key, v := range s.connections {
		if key != r.ConnectionID && v.Device == c.Device {
			return nb.OpenResponse{}, errors.New("AEP 设备已由其他连接使用")
		}
	}
	v := s.connections[r.ConnectionID]
	if v == nil || v.config != c {
		if v != nil {
			v.stop()
		}
		var nonce [16]byte
		if _, err := rand.Read(nonce[:]); err != nil {
			return nb.OpenResponse{}, err
		}
		v = &session{config: c, id: fmt.Sprintf("%x", nonce)}
		s.connections[r.ConnectionID] = v
	}
	v.Lock()
	err = ctx.Err()
	if err == nil {
		err = v.ensureConnected(s)
	}
	v.Unlock()
	if err != nil {
		v.stop()
		delete(s.connections, r.ConnectionID)
		return nb.OpenResponse{}, err
	}
	if v.idle != nil {
		v.idle.Stop()
	}
	key := r.ConnectionID
	var idle *time.Timer
	idle = time.AfterFunc(5*time.Minute, func() {
		s.Lock()
		defer s.Unlock()
		if s.connections[key] == v && v.idle == idle {
			v.stop()
			delete(s.connections, key)
		}
	})
	v.idle = idle
	return nb.OpenResponse{InstanceID: v.id, OK: true}, nil
}
func (v *session) stop() {
	if v.idle != nil {
		v.idle.Stop()
	}
	v.Lock()
	defer v.Unlock()
	v.closed = true
	v.disconnect()
}
func (v *session) disconnect() {
	if v.client != nil {
		v.client.Disconnect(100)
		v.client = nil
	}
}
func (s *sink) Close(_ context.Context, id string) error {
	s.Lock()
	defer s.Unlock()
	for k, v := range s.connections {
		if v.id == id {
			v.stop()
			delete(s.connections, k)
			break
		}
	}
	return nil
}
func (s *sink) Write(ctx context.Context, r nb.WriteRequest) ([]nb.WriteResult, error) {
	s.Lock()
	v := s.connections[r.ConnectionID]
	s.Unlock()
	out := make([]nb.WriteResult, len(r.Items))
	for i, item := range r.Items {
		res := nb.WriteResult{DeliveryID: item.DeliveryID}
		var data map[string]json.RawMessage
		switch {
		case len(r.Items) != 1 || len(item.Data) > 65536 || (item.EventType != "telemetry" && item.EventType != "attribute") || json.Unmarshal(item.Data, &data) != nil || len(data) == 0:
			res.Status = nb.StatusPermanent
			res.ErrorCode = "invalid_property_report"
		case v == nil || v.id != r.InstanceID:
			res.Status = nb.StatusRetryable
			res.ErrorCode = "reopen_required"
		default:
			v.send(ctx, s, item.Data, &res)
		}
		out[i] = res
	}
	return out, nil
}
func (v *session) send(ctx context.Context, s *sink, data []byte, res *nb.WriteResult) {
	v.Lock()
	defer v.Unlock()
	res.Status = nb.StatusRetryable
	res.ErrorCode = "not_connected"
	if v.closed || ctx.Err() != nil {
		return
	}
	if v.ensureConnected(s) != nil {
		return
	}
	if ctx.Err() != nil {
		return
	}
	t := v.client.Publish(v.Topic, 1, false, data)
	select {
	case <-t.Done():
		if t.Error() == nil {
			res.Status = nb.StatusDelivered
			res.AckLevel = nb.AckDestinationAcked
			res.ErrorCode = ""
			return
		}
	case <-ctx.Done():
	case <-time.After(8 * time.Second):
	}
	v.disconnect()
	res.Status = nb.StatusUnknown
	res.SafeToRetry = new(bool)
	res.ErrorCode = "puback_unknown"
}

// Caller holds the session lock. Opening a connection must verify the remote login.
func (v *session) ensureConnected(s *sink) error {
	if v.client == nil || !v.client.IsConnectionOpen() {
		v.disconnect()
		opts := mqtt.NewClientOptions().AddBroker("ssl://mqtt.ctwing.cn:8883").SetTLSConfig(&tls.Config{MinVersion: tls.VersionTLS12, ServerName: "mqtt.ctwing.cn"}).SetProtocolVersion(4).SetClientID(v.Device).SetUsername(v.Device).SetPassword(v.password).SetAutoReconnect(false).SetConnectRetry(false).SetConnectTimeout(5 * time.Second).SetWriteTimeout(5 * time.Second)
		client := s.factory(opts)
		t := client.Connect()
		t.Wait()
		if t.Error() != nil {
			return errors.New("AEP authentication failed")
		}
		v.client = client
	}
	return nil
}
