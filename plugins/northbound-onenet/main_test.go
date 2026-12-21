package main

import (
	"context"
	"encoding/json"
	nb "github.com/thingspanel/northbound-sdk-go"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fake struct {
	code   int
	closed bool
}

func (f *fake) Disconnect(uint)                          { f.closed = true }
func (f *fake) IsConnectionOpen() bool                   { return !f.closed }
func (f *fake) send(context.Context, string, []byte) int { return f.code }
func TestSession(t *testing.T) {
	ctx := context.Background()
	var calls atomic.Int32
	f := &fake{code: 200}
	s := sink{dial: func(c config) (connection, error) { calls.Add(1); return f, nil }}
	r := nb.OpenRequest{ConnectionID: "a", Config: json.RawMessage(`{"productId":"p","deviceName":"d"}`), Secrets: map[string]string{"token": "test"}}
	a, e := s.Open(ctx, r)
	if e != nil {
		t.Fatal(e)
	}
	w := nb.WriteRequest{ConnectionID: "a", InstanceID: a.InstanceID, Items: []nb.WriteItem{{DeliveryID: "abc", EventType: "attribute", Data: json.RawMessage(`{"x":1}`)}}}
	var wg sync.WaitGroup
	for n := 0; n < 20; n++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			b, e := s.Open(ctx, r)
			if e != nil || a != b {
				t.Error("open")
			}
			o, _ := s.Write(ctx, w)
			if o[0].Status != nb.StatusDelivered || o[0].AckLevel != nb.AckDestinationAcked {
				t.Error(o)
			}
		}()
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatal(calls.Load())
	}
	for k, v := range map[int]string{0: nb.StatusUnknown, 400: nb.StatusPermanent, 503: nb.StatusRetryable} {
		f.code = k
		o, _ := s.Write(ctx, w)
		if o[0].Status != v || k == 0 && (o[0].SafeToRetry == nil || *o[0].SafeToRetry) {
			t.Fatal(o)
		}
	}
	r.ConnectionID = "b"
	if _, e = s.Open(ctx, r); e == nil {
		t.Fatal("duplicate device")
	}
	r.ConnectionID = "a"
	r.Secrets["token"] = "new"
	b, e := s.Open(ctx, r)
	if e != nil || a == b || !f.closed {
		t.Fatal("rotation")
	}
	s.Close(ctx, a.InstanceID)
	if len(s.sessions) != 1 {
		t.Fatal("stale close")
	}
	s.Close(ctx, b.InstanceID)
	if len(s.sessions) != 0 {
		t.Fatal("close")
	}
}
func TestProtocol(t *testing.T) {
	for _, r := range []string{`{"productId":"p","deviceName":"d","host":"evil"}`, `{"productId":"p","deviceName":"#"}`, `{"productId":"p","deviceName":"d","token":"t"}`} {
		if _, e := parse([]byte(r), map[string]string{"token": "t"}); e == nil {
			t.Fatal(r)
		}
	}
	i := nb.WriteItem{EventType: "telemetry", OccurredAt: time.UnixMilli(123), Data: json.RawMessage(`{"x":9007199254740993}`)}
	if b := string(encode(i, "9")); b != `{"id":"9","params":{"x":{"time":123,"value":9007199254740993}},"version":"1.0"}` {
		t.Fatal(b)
	}
	i.EventType = "event"
	if encode(i, "9") != nil {
		t.Fatal("event")
	}
}

func TestReplyMatching(t *testing.T) {
	b := broker{replies: make(chan reply, 2)}
	b.replies <- reply{"old", 200}
	b.replies <- reply{"current", 400}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if b.awaitReply(ctx, "current") != 400 {
		t.Fatal("wrong receipt")
	}
	cancel()
	if b.awaitReply(ctx, "missing") != 0 {
		t.Fatal("missing receipt")
	}
}
