// Package mosquittodriver implements the bounded, asynchronous control plane of
// the community Mosquitto plugin. It never calls broker APIs from a Go worker.
package mosquittodriver

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	bc "project/internal/brokercontract"
)

type Config struct {
	OwnerURL, Token, Cell, Instance string
	MaxPending, MaxSessions         int
	Timeout                         time.Duration
	RuntimeFencing                  bool
}
type session struct {
	id                                          uint64
	pointer                                     uintptr
	request                                     bc.AuthRequest
	grant                                       bc.Grant
	ready, connected, refreshing                bool
	result                                      error
	refreshAt                                   time.Time
	credentialAckPending, credentialAckInFlight bool
	credentialAck                               bc.CredentialLeaseAck
	credentialAckNext                           time.Time
	cancel                                      context.CancelFunc
	eventSeq                                    uint64
	lastObservation                             time.Time
	pluginStatuses                              map[string]pluginStatus
	pluginStatusOrder                           []string
	pluginStatusCursor                          int
	closed                                      bool
	retireAt                                    time.Time
}

type pluginStatus struct {
	topic             string
	payload           []byte
	qos               byte
	lastEmitted       time.Time
	disconnectPending bool
}
type Completion struct {
	ID        string
	Pointer   uintptr
	Allow     bool
	Temporary bool
}
type Driver struct {
	mu                             sync.Mutex
	cfg                            Config
	http                           *http.Client
	sessions                       map[uintptr]*session
	pending                        map[string]*session
	sequence                       uint64
	ingestionSequence              uint64
	activeAuth                     int
	activeCredentialAcks           int
	bootID                         string
	ctx                            context.Context
	cancel                         context.CancelFunc
	runtimeFences                  map[string]uint64
	runtimeAcks                    []bc.RuntimeFenceAck
	runtimePending                 *bc.RuntimeSyncResponse
	runtimeValidUntil, runtimeNext time.Time
	runtimePendingDeadline         time.Time
	runtimeSyncing                 bool
}

func New(cfg Config) (*Driver, error) {
	u, err := url.Parse(cfg.OwnerURL)
	if err != nil || u.User != nil || u.Host == "" || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("invalid owner URL")
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback())) {
		return nil, errors.New("owner requires HTTPS or loopback HTTP")
	}
	if len(cfg.Token) < 32 || cfg.Cell == "" || cfg.Instance == "" {
		return nil, errors.New("owner service token, cell and instance required")
	}
	if cfg.MaxPending > 1024 || cfg.MaxSessions > 200000 {
		return nil, errors.New("authentication or session capacity exceeds supported bound")
	}
	if cfg.MaxPending <= 0 {
		cfg.MaxPending = 128
	}
	if cfg.MaxSessions <= 0 {
		cfg.MaxSessions = 65536
	}
	if cfg.Timeout <= 0 || cfg.Timeout > 2*time.Second {
		cfg.Timeout = 2 * time.Second
	}
	ctx, cancel := context.WithCancel(context.Background())
	// Preserve the default TLS and proxy policy but retain owner connections
	// across authentication bursts instead of redialing on every grant tick.
	transport := http.DefaultTransport
	if base, ok := transport.(*http.Transport); ok {
		pool := base.Clone()
		pool.MaxIdleConnsPerHost = min(cfg.MaxPending, 64)
		pool.IdleConnTimeout = 25 * time.Second
		transport = pool
	}
	d := &Driver{cfg: cfg, http: &http.Client{Transport: transport, Timeout: cfg.Timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, sessions: map[uintptr]*session{}, pending: map[string]*session{}, bootID: nonce(), ctx: ctx, cancel: cancel}
	if cfg.RuntimeFencing {
		started := time.Now()
		response, e := d.requestRuntime(nil)
		if e != nil {
			cancel()
			return nil, e
		}
		d.installRuntimeLocked(response)
		d.runtimeValidUntil = started.Add(10 * time.Second)
	}
	return d, nil
}
func nonce() string {
	var b [16]byte
	if _, e := rand.Read(b[:]); e != nil {
		panic(e)
	}
	return hex.EncodeToString(b[:])
}

// The random boot prefix plus a monotonic counter distinguishes legitimate
// identical publications without entropy/system I/O in a publish callback.
func (d *Driver) nextIngestionID() (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.nextIngestionIDLocked()
}

func (d *Driver) nextIngestionIDLocked() (string, error) {
	if d.ingestionSequence == ^uint64(0) {
		return "", errors.New("ingestion identity capacity exhausted")
	}
	d.ingestionSequence++
	return "mosq-" + d.bootID + "-" + strconv.FormatUint(d.ingestionSequence, 16), nil
}

// Begin copies all credentials before returning to the C callback. A duplicate
// pending ClientID is rejected, so delayed completion cannot bind another socket.
func (d *Driver) Begin(ptr uintptr, wireID, user, password, peer string, protocol int) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.ctx.Err() != nil || wireID == "" || len(wireID) > 1024 || len(user) > 2048 || len(password) > 4096 || d.activeAuth >= d.cfg.MaxPending || len(d.pending) >= d.cfg.MaxPending || len(d.sessions) >= d.cfg.MaxSessions {
		return false
	}
	if _, ok := d.pending[wireID]; ok {
		return false
	}
	if old := d.sessions[ptr]; old != nil {
		old.cancel()
		if d.pending[old.request.WireClientID] == old {
			delete(d.pending, old.request.WireClientID)
		}
		delete(d.sessions, ptr)
	}
	d.sequence++
	d.activeAuth++
	ctx, cancel := context.WithCancel(d.ctx)
	s := &session{id: d.sequence, pointer: ptr, cancel: cancel, request: bc.AuthRequest{RequestID: nonce(), Provider: "mosquitto", BrokerCell: d.cfg.Cell, BrokerInstance: d.cfg.Instance, ConnectionNonce: nonce(), WireClientID: wireID, Username: user, Password: password, Peer: peer, Protocol: protocol}}
	d.sessions[ptr] = s
	d.pending[wireID] = s
	go d.authenticate(ctx, s, s.request, false)
	return true
}

var errOwnerTemporarilyUnavailable = errors.New("owner authentication temporarily unavailable")

func (d *Driver) requestGrant(ctx context.Context, request bc.AuthRequest) (bc.Grant, error) {
	var grant bc.Grant
	body, err := json.Marshal(request)
	if err != nil {
		return grant, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(d.cfg.OwnerURL, "/")+"/v1/authenticate", bytes.NewReader(body))
	if err != nil {
		return grant, err
	}
	req.Header.Set("Authorization", "Bearer "+d.cfg.Token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := d.http.Do(req)
	if err != nil {
		return grant, ownerTransportError(err)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return grant, errOwnerTemporarilyUnavailable
	default:
		return grant, errors.New("owner rejected authentication")
	}

	const maxResponseBytes = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return grant, ownerTransportError(err)
	}
	if len(raw) > maxResponseBytes || bc.ValidateUniqueJSON(raw) != nil {
		return grant, errors.New("invalid authentication response")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&grant); err != nil {
		return grant, err
	}
	if decoder.Decode(new(any)) != io.EOF {
		return grant, errors.New("invalid authentication response")
	}
	if err := bc.ValidateGrant(grant); err != nil {
		return grant, err
	}
	if remaining := time.Until(grant.ExpiresAt); !grant.Allow || grant.ConnectionID == "" || remaining <= 0 || remaining > 300*time.Second {
		return grant, errors.New("invalid or denied grant")
	}
	return grant, nil
}

func ownerTransportError(err error) error {
	var timeout net.Error
	var network *net.OpError
	if (errors.As(err, &timeout) && timeout.Timeout()) || errors.As(err, &network) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return errOwnerTemporarilyUnavailable
	}
	return err
}

func (d *Driver) authenticate(ctx context.Context, s *session, request bc.AuthRequest, refresh bool) {
	grant, err := d.requestGrant(ctx, request)
	d.mu.Lock()
	defer d.mu.Unlock()
	d.activeAuth--
	if d.sessions[s.pointer] != s || s.closed || ctx.Err() != nil {
		return
	}
	s.refreshing = false
	s.ready = true
	s.refreshAt = time.Now().Add(5 * time.Second)
	// An unavailable Owner has not made a new authorization decision.
	// Keep the existing grant and its deadline; snapshot still enforces expiry and fences.
	if refresh && errors.Is(err, errOwnerTemporarilyUnavailable) {
		return
	}
	if err == nil && !d.runtimeGrantAllowedLocked(grant) {
		err = errors.New("runtime route fence denied grant")
	}
	if refresh && err == nil && (grant.ConnectionID != s.grant.ConnectionID || grant.Principal != s.grant.Principal || grant.RouteEpoch != s.grant.RouteEpoch) {
		err = errors.New("grant identity changed")
	}
	s.result = err
	if err == nil {
		s.grant = grant
	} else if refresh {
		s.grant.Allow = false
		s.credentialAckPending = true
		s.credentialAck = bc.CredentialLeaseAck{BrokerCell: d.cfg.Cell, BrokerInstance: d.cfg.Instance, ConnectionID: s.grant.ConnectionID, ExpiresAt: s.grant.ExpiresAt}
		d.startCredentialAckLocked(s)
	}
}

// Poll runs only on the broker main thread. C passes the returned ClientID to
// mosquitto_complete_basic_auth without dereferencing any retained client pointer.
func (d *Driver) Poll() *Completion {
	d.mu.Lock()
	defer d.mu.Unlock()
	for id, s := range d.pending {
		if !s.ready {
			continue
		}
		delete(d.pending, id)
		ok := s.result == nil && d.runtimeGrantAllowedLocked(s.grant)
		if !ok {
			s.cancel()
			delete(d.sessions, s.pointer)
		}
		return &Completion{ID: id, Pointer: s.pointer, Allow: ok, Temporary: errors.Is(s.result, errOwnerTemporarilyUnavailable)}
	}
	return nil
}
func (d *Driver) Connected(ptr uintptr) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if s := d.sessions[ptr]; s != nil && s.ready && s.result == nil {
		s.connected = true
	}
}
func (d *Driver) Closed(ptr uintptr) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if s := d.sessions[ptr]; s != nil {
		s.cancel()
		if d.pending[s.request.WireClientID] == s {
			delete(d.pending, s.request.WireClientID)
		}
		if s.connected {
			s.closed = true
			s.connected = false
			if len(s.pluginStatusOrder) > 0 {
				for _, id := range s.pluginStatusOrder {
					status := s.pluginStatuses[id]
					status.disconnectPending = true
					s.pluginStatuses[id] = status
				}
				s.retireAt = s.grant.ExpiresAt
			} else {
				s.retireAt = time.Now().Add(5 * time.Second)
			}
			s.request.Password = ""
		} else {
			delete(d.sessions, ptr)
		}
	}
}
func (d *Driver) IsClosed(ptr uintptr) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	s := d.sessions[ptr]
	return s != nil && s.closed
}

// Tick refreshes a bounded subset of sessions asynchronously.
func (d *Driver) Tick() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.tickRuntimeLocked()
	n := 0
	for ptr, s := range d.sessions {
		if s.credentialAckPending && !s.credentialAckInFlight && !time.Now().Before(s.credentialAckNext) {
			d.startCredentialAckLocked(s)
		}
		if s.closed {
			if !time.Now().Before(s.grant.ExpiresAt) || (!hasPendingPluginStatus(s) && time.Now().After(s.retireAt)) {
				delete(d.sessions, ptr)
			}
			continue
		}
		if s.ready && !s.connected {
			if _, pending := d.pending[s.request.WireClientID]; !pending && time.Now().After(s.refreshAt) {
				s.cancel()
				delete(d.sessions, ptr)
				continue
			}
		}
		if n >= d.cfg.MaxPending || d.activeAuth >= d.cfg.MaxPending {
			break
		}
		if s.connected && !s.refreshing && time.Now().After(s.refreshAt) {
			s.refreshing = true
			d.activeAuth++
			n++
			go d.authenticate(d.ctx, s, s.request, true)
		}
	}
}
func (d *Driver) snapshot(ptr uintptr) (bc.Grant, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	s := d.sessions[ptr]
	if s == nil || s.closed || s.result != nil || !s.grant.Allow || !time.Now().Before(s.grant.ExpiresAt) || !d.runtimeGrantAllowedLocked(s.grant) {
		return bc.Grant{}, errors.New("no active grant")
	}
	return s.grant, nil
}

// Authorize is called for WRITE, READ and SUBSCRIBE. READ checks every delivery,
// including old durable subscriptions, against the current lease.
func (d *Driver) Authorize(ptr uintptr, access int, topic string, size int, qos byte, retain bool) bool {
	g, err := d.snapshot(ptr)
	if err != nil {
		return false
	}
	maxSize := g.Policy.MaxPayload
	// The service receives a transport envelope containing base64 plus trusted
	// metadata. AuthorizePayload separately enforces the decoded business limit.
	if access == 1 && g.Principal.Kind == bc.PrincipalService && strings.HasPrefix(topic, bc.IngressPrefix+"/") {
		maxSize = bc.MaxEnvelopeBytes
	}
	if size < 0 || size > maxSize || qos > g.Policy.MaxQoS {
		return false
	}
	if access == 1 && (bc.IsControlledDownlinkTopic(topic) || protectedDownlinkTopic(g, topic)) && g.BindingPhase == "connecting" {
		return false
	}
	action := bc.Action("publish")
	switch access {
	case 2:
	case 1:
		action = bc.Action("receive")
	case 4:
		action = bc.Action("subscribe")
	default:
		return false
	}
	if retain && g.Policy.RetainProfile == "live-ingress" && access == 2 {
		return false
	}
	if access == 4 && pluginServiceGrant(g) && pluginSubscribeFilterAllowed(g, topic) {
		return true
	}
	return bc.AuthorizeTopic(g.Principal, g.Policy, action, topic) == nil
}

// Rewrite performs no I/O: identity and policy come from the immutable lease.
func (d *Driver) Rewrite(ptr uintptr, topic string, payload []byte, qos byte, retain bool) (string, []byte, bool, error) {
	g, e := d.snapshot(ptr)
	if e != nil {
		return "", nil, false, e
	}
	if string(g.Principal.Kind) == "service" {
		if !d.Authorize(ptr, 2, topic, len(payload), qos, retain) {
			return "", nil, false, errors.New("service publish denied")
		}
		if bc.IsCommandFrame(payload) {
			f, err := bc.ParseCommandFrame(payload, time.Now())
			if err != nil || f.WireTopic != topic || retain {
				return "", nil, false, errors.New("command storage frame denied")
			}
			canonical := f.CanonicalTopic
			if canonical == "" {
				canonical = f.WireTopic
			}
			if bc.AuthorizeTopic(g.Principal, g.Policy, bc.ActionPublish, canonical) != nil {
				return "", nil, false, errors.New("command canonical topic denied")
			}
		} else if bc.IsControlledDownlinkTopic(topic) || protectedDownlinkTopic(g, topic) {
			return "", nil, false, errors.New("command requires durable storage frame")
		}
		if pluginServiceGrant(g) {
			if !pluginUplinkTopicAllowed(g, topic) || bc.IsInternalResource(topic) || bc.IsCommandFrame(payload) || bc.IsControlledDownlinkTopic(topic) {
				return "", nil, false, errors.New("plugin service publish denied")
			}
			outTopic, outPayload, outRetain, err := d.encodePluginIngress(g, topic, payload, qos, retain)
			if err == nil {
				d.rememberPluginStatus(ptr, g, topic, payload, qos, retain)
			}
			return outTopic, outPayload, outRetain, err
		}
		return topic, payload, retain, nil
	}
	if !d.Authorize(ptr, 2, topic, len(payload), qos, retain) {
		return "", nil, false, errors.New("publish denied")
	}
	if g.Policy.RetainProfile == "wire-retained" {
		return "", nil, false, errors.New("wire-retained ingress requires certified side channel")
	}
	t, e := bc.IngressTopic(g.Principal.TenantID, g.Principal.DeviceID, []byte(topic))
	if e != nil {
		return "", nil, false, e
	}
	if retain && len(payload) == 0 && g.Policy.RetainProfile == "platform-retained" {
		return t, []byte{}, true, nil
	}
	ingestionID, e := d.nextIngestionID()
	if e != nil {
		return "", nil, false, e
	}
	m := bc.Metadata{PluginContextID: g.PluginContextID, ContractVersion: "1", TenantID: g.Principal.TenantID, PrincipalKind: g.Principal.Kind, BrokerCell: d.cfg.Cell, BrokerInstance: d.cfg.Instance, ConnectionID: g.ConnectionID, IngestionID: ingestionID, RouteEpoch: g.RouteEpoch, PolicyVersion: g.PolicyVersion, MappingVersion: g.MappingVersion, OriginalQoS: qos, OriginalRetain: retain, ObservedAt: time.Now().UTC()}
	// EncodeEnvelope sets the original wire topic from this fixed transport value.
	m.OriginalTopicB64 = base64Topic(topic)
	b, e := bc.EncodeEnvelope(g.Principal, m, payload)
	if e == nil && g.PluginContextID != "" {
		d.rememberPluginStatus(ptr, g, topic, payload, qos, retain)
	}
	return t, b, retain, e
}
func base64Topic(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
func (d *Driver) Close() {
	d.cancel()
	if d.http != nil {
		d.http.CloseIdleConnections()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, s := range d.sessions {
		s.cancel()
	}
	d.sessions = map[uintptr]*session{}
	d.pending = map[string]*session{}
}
func (d *Driver) Stats() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return fmt.Sprintf("sessions=%d pending=%d limit=%s", len(d.sessions), len(d.pending), strconv.Itoa(d.cfg.MaxSessions))
}

// Observation snapshots the connection-scoped principal on the broker thread.
// Online/offline use sequence 1/2, making late online unable to revive a tombstone.
func (d *Driver) Observation(ptr uintptr, online bool) (string, []byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	s := d.sessions[ptr]
	if s == nil || s.result != nil || !s.grant.Allow {
		return "", nil, errors.New("no connection grant")
	}
	if s.grant.PluginContextID != "" {
		return "", nil, errors.New("plugin context status is reported by the SDK")
	}
	return d.observationLocked(s, online)
}
func (d *Driver) observationLocked(s *session, online bool) (string, []byte, error) {
	g := s.grant
	if g.Principal.Kind == bc.PrincipalService {
		return "", nil, errors.New("service has no device state")
	}
	s.eventSeq++
	s.lastObservation = time.Now()
	return bc.EncodeState(bc.StateObservation{ContractVersion: "1", Principal: g.Principal, BrokerCell: d.cfg.Cell, BrokerInstance: d.cfg.Instance, NodeBootID: d.bootID, ConnectionID: g.ConnectionID, RouteEpoch: g.RouteEpoch, MappingVersion: g.MappingVersion, PolicyVersion: g.PolicyVersion, EventSeq: s.eventSeq, Online: online, ObservedAt: time.Now().UTC()})
}

// NextObservation is polled from the main broker thread. It emits at most one
// fresh online observation per active connection per 30 seconds, with no queue.
func (d *Driver) NextObservation() (string, []byte, error) {
	d.mu.Lock()
	for _, s := range d.sessions {
		if !s.grant.Allow || s.grant.PluginContextID == "" || s.result != nil || !time.Now().Before(s.grant.ExpiresAt) {
			continue
		}
		topic, payload, qos, id, ok := d.nextPluginStatusLocked(s, time.Now())
		if !ok {
			continue
		}
		g := s.grant
		d.mu.Unlock()
		outTopic, body, _, err := d.encodePluginIngressWithID(g, topic, payload, qos, false, id, time.Now().UTC())
		return outTopic, body, err
	}
	for _, s := range d.sessions {
		if s.connected && s.result == nil && s.grant.Allow && s.grant.Principal.Kind != bc.PrincipalService && s.grant.PluginContextID == "" && time.Since(s.lastObservation) >= 30*time.Second {
			topic, payload, err := d.observationLocked(s, true)
			d.mu.Unlock()
			return topic, payload, err
		}
	}
	d.mu.Unlock()
	return "", nil, nil
}

// RewriteWill is only used by the ACL_WRITE callback after the matching socket
// offline/disconnect callback, while Mosquitto is delivering that socket's Will.
// The original Will remains in the broker's native wire path. This authenticated
// side channel is the only business ingress and never guesses a current identity
// from a ClientID. Delayed/restored Wills without a valid bound grant are denied.
func (d *Driver) RewriteWill(ptr uintptr, topic string, payload []byte, qos byte, retain bool) (string, []byte, bool, error) {
	d.mu.Lock()
	s := d.sessions[ptr]
	if s == nil || !s.closed || s.result != nil || !s.grant.Allow || !time.Now().Before(s.grant.ExpiresAt) {
		d.mu.Unlock()
		return "", nil, false, errors.New("no bound will grant")
	}
	g := s.grant
	d.mu.Unlock()
	// A device Will uses the preserved native wire path. It must never inject
	// an actuator command or impersonate a private service storage frame.
	if g.Principal.Kind != bc.PrincipalService && (bc.IsControlledDownlinkTopic(topic) || bc.IsCommandFrame(payload)) {
		return "", nil, false, errors.New("device will cannot originate command storage")
	}
	if len(payload) > g.Policy.MaxPayload || qos > g.Policy.MaxQoS || bc.AuthorizeTopic(g.Principal, g.Policy, bc.ActionPublish, topic) != nil {
		return "", nil, false, errors.New("will denied")
	}
	if retain && g.Policy.RetainProfile == bc.RetainedLiveIngress {
		return "", nil, false, errors.New("retained will not certified")
	}
	if g.Principal.Kind == bc.PrincipalService {
		if pluginServiceGrant(g) && pluginUplinkTopicAllowed(g, topic) && isPluginStatusWill(g, topic) {
			if string(payload) != "0" {
				return "", nil, false, errors.New("closed plugin status Will must report offline")
			}
			outTopic, outPayload, outRetain, err := d.encodePluginIngress(g, topic, payload, qos, retain)
			if err == nil {
				d.rememberPluginStatus(ptr, g, topic, payload, qos, retain)
			}
			return outTopic, outPayload, outRetain, err
		}
		return "", nil, retain, nil
	}
	target, e := bc.IngressTopic(g.Principal.TenantID, g.Principal.DeviceID, []byte(topic))
	if e != nil {
		return "", nil, false, e
	}
	if retain && len(payload) == 0 && g.Policy.RetainProfile == bc.RetainedPlatform {
		return target, []byte{}, retain, nil
	}
	ingestionID, e := d.nextIngestionID()
	if e != nil {
		return "", nil, false, e
	}
	b, e := bc.EncodeEnvelope(g.Principal, bc.Metadata{PluginContextID: g.PluginContextID, ContractVersion: "1", TenantID: g.Principal.TenantID, PrincipalKind: g.Principal.Kind, BrokerCell: d.cfg.Cell, BrokerInstance: d.cfg.Instance, ConnectionID: g.ConnectionID, IngestionID: ingestionID, RouteEpoch: g.RouteEpoch, PolicyVersion: g.PolicyVersion, MappingVersion: g.MappingVersion, OriginalTopicB64: bc.EncodeOriginalTopic([]byte(topic)), OriginalQoS: qos, OriginalRetain: retain, ObservedAt: time.Now().UTC()}, payload)
	if e == nil && g.PluginContextID != "" {
		if isPluginStatusWill(g, topic) && string(payload) != "0" {
			return "", nil, false, errors.New("closed plugin status Will must report offline")
		}
		d.rememberPluginStatus(ptr, g, topic, payload, qos, retain)
	}
	return target, b, retain, e
}
