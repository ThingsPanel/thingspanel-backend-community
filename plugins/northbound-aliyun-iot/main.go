package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	nb "github.com/thingspanel/northbound-sdk-go"
)

type config struct {
	Endpoint   string `json:"endpoint"`
	ProductKey string `json:"productKey"`
	DeviceName string `json:"deviceName"`
}

var legacy = regexp.MustCompile(`^([a-zA-Z0-9]+)\.iot-as-mqtt\.[a-z]+-[a-z0-9-]+\.aliyuncs\.com$`)
var instance = regexp.MustCompile(`^iot-[a-z0-9-]+\.mqtt\.iot\.aliyuncs\.com$`)
var product = regexp.MustCompile(`^[A-Za-z0-9]{1,20}$`)
var device = regexp.MustCompile(`^[A-Za-z0-9_.:@-]{1,32}$`)

func parse(raw json.RawMessage, s map[string]string) (config, bool) {
	var c config
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if !json.Valid(raw) || d.Decode(&c) != nil || !product.MatchString(c.ProductKey) || !device.MatchString(c.DeviceName) || len(s) != 1 || strings.TrimSpace(s["deviceSecret"]) == "" {
		return c, false
	}
	m := legacy.FindStringSubmatch(c.Endpoint)
	return c, instance.MatchString(c.Endpoint) || len(m) == 2 && strings.EqualFold(m[1], c.ProductKey)
}
func options(c config, key, ts string) *mqtt.ClientOptions {
	id := c.ProductKey + "." + c.DeviceName
	mac := hmac.New(sha256.New, []byte(key))
	fmt.Fprintf(mac, "clientId%sdeviceName%sproductKey%stimestamp%s", id, c.DeviceName, c.ProductKey, ts)
	return mqtt.NewClientOptions().AddBroker("ssl://" + c.Endpoint + ":1883").SetTLSConfig(&tls.Config{MinVersion: tls.VersionTLS12, ServerName: c.Endpoint}).SetClientID(id + "|securemode=2,signmethod=hmacsha256,timestamp=" + ts + "|").SetUsername(c.DeviceName + "&" + c.ProductKey).SetPassword(hex.EncodeToString(mac.Sum(nil))).SetAutoReconnect(false).SetConnectTimeout(5 * time.Second).SetWriteTimeout(5 * time.Second).SetKeepAlive(60 * time.Second)
}

type session struct {
	cfg         config
	fingerprint [32]byte
	client      mqtt.Client
	refs        int
}
type handle struct {
	connection string
	*session
}
type sink struct {
	sync.Mutex
	handles   map[string]handle
	newClient func(*mqtt.ClientOptions) mqtt.Client
}

func (*sink) Describe() nb.Descriptor {
	return nb.Descriptor{ContractVersion: nb.ContractVersion, ID: "io.thingspanel.sink.aliyun-iot", Version: "1.0.0", DisplayName: "阿里云物联网平台", Description: "通过 MQTT TLS 上报单个云设备的物模型属性", Capabilities: nb.Capabilities{EventTypes: []string{"telemetry", "attribute"}, AckLevel: nb.AckDestinationAcked, Idempotency: "none", MaxBatchEvents: 1}, ConfigSchema: json.RawMessage(`{"type":"object","required":["endpoint","productKey","deviceName"],"additionalProperties":false,"properties":{"endpoint":{"type":"string","title":"MQTT 接入域名"},"productKey":{"type":"string","title":"ProductKey"},"deviceName":{"type":"string","title":"DeviceName"}}}`), SecretFields: []string{"deviceSecret"}, Limits: nb.Limits{MaxBatchEvents: 1, MaxPayloadBytes: 128 * 1024, MaxInFlight: 1}}
}
func (*sink) Health(context.Context) error { return nil }
func (*sink) Validate(_ context.Context, r json.RawMessage, s map[string]string) nb.ValidationResult {
	_, ok := parse(r, s)
	if !ok {
		return nb.ValidationResult{Message: "请检查 MQTT 接入域名和设备三元组"}
	}
	return nb.ValidationResult{OK: true}
}

// Serialize lifecycle and QoS 1 sends. A transient second Open must never kick the first session offline.
func (s *sink) Open(ctx context.Context, r nb.OpenRequest) (nb.OpenResponse, error) {
	c, ok := parse(r.Config, r.Secrets)
	if !ok || r.ConnectionID == "" {
		return nb.OpenResponse{}, errors.New("invalid device configuration")
	}
	s.Lock()
	defer s.Unlock()
	key := r.Secrets["deviceSecret"]
	p := &session{cfg: c, fingerprint: sha256.Sum256([]byte(key))}
	for _, h := range s.handles {
		if h.cfg.ProductKey == c.ProductKey && h.cfg.DeviceName == c.DeviceName {
			if h.connection != r.ConnectionID || h.cfg != c || h.fingerprint != p.fingerprint {
				return nb.OpenResponse{}, errors.New("device already in use")
			}
			p = h.session
			break
		}
	}
	if ctx.Err() != nil {
		return nb.OpenResponse{}, ctx.Err()
	}
	if p.client == nil || !p.client.IsConnectionOpen() {
		client := s.newClient(options(c, key, strconv.FormatInt(time.Now().UnixMilli(), 10)))
		t := client.Connect()
		t.Wait()
		if t.Error() != nil {
			return nb.OpenResponse{}, errors.New("MQTT TLS connection failed")
		}
		p.client = client
	}
	var b [16]byte
	rand.Read(b[:])
	id := hex.EncodeToString(b[:])
	if s.handles == nil {
		s.handles = make(map[string]handle)
	}
	p.refs++
	s.handles[id] = handle{r.ConnectionID, p}
	time.AfterFunc(time.Minute, func() { _ = s.Close(context.Background(), id) })
	return nb.OpenResponse{OK: true, InstanceID: id}, nil
}
func (s *sink) Close(_ context.Context, id string) error {
	s.Lock()
	defer s.Unlock()
	if h, ok := s.handles[id]; ok {
		delete(s.handles, id)
		h.refs--
		if h.refs == 0 {
			h.client.Disconnect(100)
		}
	}
	return nil
}
func payload(it nb.WriteItem) []byte {
	var props map[string]json.RawMessage
	if (it.EventType != "telemetry" && it.EventType != "attribute") || json.Unmarshal(it.Data, &props) != nil || len(props) == 0 {
		return nil
	}
	b, _ := json.Marshal(map[string]any{"id": strconv.FormatInt(time.Now().UnixNano(), 10), "version": "1.0", "method": "thing.event.property.post", "params": props})
	if len(b) > 128*1024 {
		return nil
	}
	return b
}
func (s *sink) Write(ctx context.Context, r nb.WriteRequest) ([]nb.WriteResult, error) {
	s.Lock()
	defer s.Unlock()
	h, ok := s.handles[r.InstanceID]
	out := make([]nb.WriteResult, len(r.Items))
	for i, it := range r.Items {
		v := &out[i]
		v.DeliveryID = it.DeliveryID
		b := payload(it)
		switch {
		case len(r.Items) != 1 || b == nil:
			v.Status = nb.StatusPermanent
			v.ErrorCode = "invalid_properties"
		case !ok || h.connection != r.ConnectionID || ctx.Err() != nil || !h.client.IsConnectionOpen():
			v.Status = nb.StatusRetryable
			v.ErrorCode = "session_unavailable"
			safe := true
			v.SafeToRetry = &safe
		default:
			t := h.client.Publish("/sys/"+h.cfg.ProductKey+"/"+h.cfg.DeviceName+"/thing/event/property/post", 1, false, b)
			if t.WaitTimeout(6*time.Second) && t.Error() == nil {
				v.Status = nb.StatusDelivered
				v.AckLevel = nb.AckDestinationAcked
			} else {
				v.Status = nb.StatusUnknown
				v.ErrorCode = "puback_unconfirmed"
				v.SafeToRetry = new(bool)
				h.client.Disconnect(0)
			}
		}
	}
	return out, nil
}
func main() {
	host := flag.String("host", "127.0.0.1", "listen host")
	port := flag.Int("port", 18084, "listen port")
	token := flag.String("token", os.Getenv("NB_PLUGIN_TOKEN"), "platform bearer token")
	flag.Parse()
	if strings.TrimSpace(*token) == "" {
		log.Fatal("token required")
	}
	server := http.Server{Addr: net.JoinHostPort(*host, strconv.Itoa(*port)), Handler: nb.NewServer(&sink{newClient: mqtt.NewClient}, nb.ServerOptions{Token: *token}), ReadHeaderTimeout: 5 * time.Second}
	log.Fatal(server.ListenAndServe())
}
