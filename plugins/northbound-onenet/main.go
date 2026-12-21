package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"flag"
	"log"
	"net"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	nb "github.com/thingspanel/northbound-sdk-go"
)

const host = "studio-mqtts.heclouds.com"
const limit = 64 * 1024

var valid = regexp.MustCompile("^[A-Za-z0-9_.-]{1,64}$")
var sequence atomic.Int64

type config struct{ product, device, token string }

func (c config) topic() string { return "$sys/" + c.product + "/" + c.device + "/thing/property/post" }
func parse(raw json.RawMessage, s map[string]string) (config, error) {
	var m map[string]string
	if json.Unmarshal(raw, &m) != nil || len(m) != 2 || !valid.MatchString(m["productId"]) || !valid.MatchString(m["deviceName"]) || len(s) != 1 || strings.TrimSpace(s["token"]) == "" || len(s["token"]) > 65535 {
		return config{}, errors.New("expected productId, deviceName and secrets.token")
	}
	return config{m["productId"], m["deviceName"], s["token"]}, nil
}

type sink struct {
	mu       sync.Mutex
	sessions map[string]*session
	dial     func(config) (connection, error)
}
type session struct {
	sync.Mutex
	config
	id     string
	closed bool
	idle   *time.Timer
	connection
}
type connection interface {
	IsConnectionOpen() bool
	Disconnect(uint)
	send(context.Context, string, []byte) int
}

func (*sink) Describe() nb.Descriptor {
	return nb.Descriptor{
		ContractVersion: nb.ContractVersion, ID: "io.thingspanel.sink.onenet", Version: "1.0.0", DisplayName: "中国移动 OneNET",
		Capabilities: nb.Capabilities{EventTypes: []string{"telemetry", "attribute"}, AckLevel: nb.AckDestinationAcked, Idempotency: "none", MaxBatchEvents: 1},
		Limits:       nb.Limits{MaxBatchEvents: 1, MaxPayloadBytes: limit, MaxInFlight: 1},
		ConfigSchema: json.RawMessage(`{"type":"object","additionalProperties":false,"required":["productId","deviceName"],"properties":{"productId":{"type":"string"},"deviceName":{"type":"string"}}}`), SecretFields: []string{"token"}}
}
func (*sink) Health(context.Context) error { return nil }
func (*sink) Validate(_ context.Context, r json.RawMessage, secrets map[string]string) nb.ValidationResult {
	if _, err := parse(r, secrets); err != nil {
		return nb.ValidationResult{Message: err.Error()}
	}
	return nb.ValidationResult{OK: true}
}
func (s *sink) Open(ctx context.Context, r nb.OpenRequest) (nb.OpenResponse, error) {
	c, err := parse(r.Config, r.Secrets)
	if err != nil {
		return nb.OpenResponse{}, err
	}
	if strings.TrimSpace(r.ConnectionID) == "" {
		return nb.OpenResponse{}, errors.New("missing connectionId")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sessions == nil {
		s.sessions = map[string]*session{}
	}
	for key, x := range s.sessions {
		if key != r.ConnectionID && x.topic() == c.topic() {
			return nb.OpenResponse{}, errors.New("cloud device already assigned")
		}
	}
	x := s.sessions[r.ConnectionID]
	if x == nil || x.config != c {
		if x != nil {
			x.stop()
		}
		x = &session{config: c, id: strconv.FormatInt(time.Now().UnixNano(), 10)}
		s.sessions[r.ConnectionID] = x
	}
	x.Lock()
	err = ctx.Err()
	if err == nil {
		err = x.ensureConnected(s.dial)
	}
	x.Unlock()
	if err != nil {
		x.stop()
		delete(s.sessions, r.ConnectionID)
		return nb.OpenResponse{}, err
	}
	if x.idle != nil {
		x.idle.Stop()
	}
	key := r.ConnectionID
	var idle *time.Timer
	idle = time.AfterFunc(5*time.Minute, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.sessions[key] == x && x.idle == idle {
			x.stop()
			delete(s.sessions, key)
		}
	})
	x.idle = idle
	return nb.OpenResponse{OK: true, InstanceID: x.id}, nil
}
func (x *session) stop() {
	if x.idle != nil {
		x.idle.Stop()
	}
	x.Lock()
	defer x.Unlock()
	x.closed = true
	if x.connection != nil {
		x.Disconnect(100)
	}
}
func (s *sink) Close(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, x := range s.sessions {
		if x.id == id {
			x.stop()
			delete(s.sessions, k)
			break
		}
	}
	return nil
}
func encode(i nb.WriteItem, id string) []byte {
	var data map[string]json.RawMessage
	if (i.EventType != "telemetry" && i.EventType != "attribute") || json.Unmarshal(i.Data, &data) != nil || len(data) == 0 {
		return nil
	}
	params := map[string]any{}
	for k, v := range data {
		if strings.TrimSpace(k) == "" || string(v) == "null" {
			return nil
		}
		p := map[string]any{"value": v}
		if !i.OccurredAt.IsZero() {
			p["time"] = i.OccurredAt.UnixMilli()
		}
		params[k] = p
	}
	b, _ := json.Marshal(map[string]any{"id": id, "version": "1.0", "params": params})
	if len(b) > limit {
		return nil
	}
	return b
}
func (s *sink) Write(ctx context.Context, r nb.WriteRequest) ([]nb.WriteResult, error) {
	s.mu.Lock()
	x := s.sessions[r.ConnectionID]
	s.mu.Unlock()
	out := make([]nb.WriteResult, len(r.Items))
	for n, i := range r.Items {
		out[n] = nb.WriteResult{DeliveryID: i.DeliveryID, Status: nb.StatusRetryable, ErrorCode: "session_missing"}
		if x != nil && x.id == r.InstanceID {
			out[n] = x.write(ctx, i, s.dial)
		}
	}
	return out, nil
}
func (x *session) write(ctx context.Context, i nb.WriteItem, dial func(config) (connection, error)) nb.WriteResult {
	x.Lock()
	defer x.Unlock()
	r := nb.WriteResult{DeliveryID: i.DeliveryID, Status: nb.StatusPermanent, ErrorCode: "invalid_properties"}
	id := strconv.FormatInt(sequence.Add(1)%10000000000000, 10)
	b := encode(i, id)
	if b == nil {
		return r
	}
	r.Status = nb.StatusRetryable
	r.ErrorCode = "unavailable"
	if x.closed || ctx.Err() != nil {
		return r
	}
	if x.ensureConnected(dial) != nil {
		return r
	}
	if ctx.Err() != nil {
		return r
	}
	code := x.send(ctx, id, b)
	switch {
	case code == 200:
		r.Status = nb.StatusDelivered
		r.AckLevel = nb.AckDestinationAcked
		r.ErrorCode = ""
	case code == 429 || code >= 500:
		r.ErrorCode = "onenet_" + strconv.Itoa(code)
	case code > 0:
		r.Status = nb.StatusPermanent
		r.ErrorCode = "onenet_" + strconv.Itoa(code)
	default:
		r.Status = nb.StatusUnknown
		r.SafeToRetry = new(bool)
		r.ErrorCode = "reply_unknown"
	}
	return r
}

type reply struct {
	ID   string
	Code int
}
type broker struct {
	mqtt.Client
	topic   string
	replies chan reply
}

func connect(c config) (connection, error) {
	o := mqtt.NewClientOptions().AddBroker("ssl://" + host + ":8883").SetTLSConfig(&tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}).SetProtocolVersion(4).SetClientID(c.device).SetUsername(c.product).SetPassword(c.token).SetAutoReconnect(false).SetConnectTimeout(5 * time.Second).SetWriteTimeout(4 * time.Second)
	b := &broker{mqtt.NewClient(o), c.topic(), make(chan reply, 16)}
	t := b.Connect()
	t.Wait()
	if t.Error() != nil {
		return nil, errors.New("connect failed")
	}
	t = b.Subscribe(b.topic+"/reply", 1, func(_ mqtt.Client, m mqtt.Message) {
		var a reply
		if !m.Retained() && json.Unmarshal(m.Payload(), &a) == nil {
			select {
			case b.replies <- a:
			default:
			}
		}
	})
	if !t.WaitTimeout(4*time.Second) || t.Error() != nil || t.(*mqtt.SubscribeToken).Result()[b.topic+"/reply"] == 128 {
		b.Disconnect(100)
		return nil, errors.New("subscribe failed")
	}
	return b, nil
}
func (b *broker) send(ctx context.Context, id string, p []byte) int {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	t := b.Publish(b.topic, 1, false, p)
	select {
	case <-ctx.Done():
		return 0
	case <-t.Done():
		if t.Error() != nil {
			return 0
		}
	}
	return b.awaitReply(ctx, id)
}
func (b *broker) awaitReply(ctx context.Context, id string) int {
	for {
		select {
		case <-ctx.Done():
			return 0
		case a := <-b.replies:
			if a.ID == id {
				return a.Code
			}
		}
	}
}
func main() {
	h := flag.String("host", "127.0.0.1", "listen address")
	p := flag.String("port", "18083", "listen port")
	t := flag.String("token", "", "platform bearer token (or NB_PLUGIN_TOKEN)")
	flag.Parse()
	if *t == "" {
		*t = os.Getenv("NB_PLUGIN_TOKEN")
	}
	if strings.TrimSpace(*t) == "" {
		log.Fatal("missing platform token")
	}
	sequence.Store(time.Now().UnixMilli())
	srv := http.Server{Addr: net.JoinHostPort(*h, *p), Handler: nb.NewServer(&sink{}, nb.ServerOptions{Token: *t}), ReadHeaderTimeout: 5 * time.Second}
	log.Fatal(srv.ListenAndServe())
}

// Caller holds the session lock. Opening a connection must verify the remote login.
func (x *session) ensureConnected(dial func(config) (connection, error)) error {
	if x.connection == nil || !x.IsConnectionOpen() {
		if dial == nil {
			dial = connect
		}
		conn, err := dial(x.config)
		if err != nil {
			return errors.New("OneNET authentication or subscription failed")
		}
		x.connection = conn
	}
	return nil
}
