package main

import (
	"context"
	"errors"
	mqtt "github.com/eclipse/paho.mqtt.golang"
	nb "github.com/thingspanel/northbound-sdk-go"
	"sync"
	"testing"
)

type result struct {
	mqtt.Token
	err error
}

func (result) Wait() bool            { return true }
func (r result) Error() error        { return r.err }
func (result) Done() <-chan struct{} { ch := make(chan struct{}); close(ch); return ch }

type fake struct {
	mqtt.Client
	t     *testing.T
	err   error
	count int
}

func (f *fake) Connect() mqtt.Token    { return result{} }
func (f *fake) IsConnectionOpen() bool { return true }
func (f *fake) Disconnect(uint)        {}
func (f *fake) Publish(topic string, q byte, retain bool, data interface{}) mqtt.Token {
	if topic != "topic/data" || q != 1 || retain || string(data.([]byte)) != `{"temp":12}` {
		f.t.Error("invalid report")
	}
	f.count++
	return result{err: f.err}
}
func TestSession(t *testing.T) {
	ctx := context.Background()
	s := newSink()
	f := &fake{t: t}
	calls := 0
	s.factory = func(o *mqtt.ClientOptions) mqtt.Client {
		calls++
		if o.Servers[0].String() != "ssl://mqtt.ctwing.cn:8883" || o.TLSConfig.InsecureSkipVerify || o.ClientID != "device" || o.Username != "device" || o.Password != "secret" || o.AutoReconnect {
			t.Error("incorrect options")
		}
		return f
	}
	r := nb.OpenRequest{ConnectionID: "c", Config: []byte(`{"deviceId":"device","topic":"topic/data"}`), Secrets: map[string]string{"password": "secret"}}
	for _, bad := range []string{`{"deviceId":"device","topic":"#"}`, `{"deviceId":"device","topic":"x","password":"bad"}`, `{"deviceId":"device","topic":"x","host":"example.org"}`} {
		if s.Validate(ctx, []byte(bad), r.Secrets).OK {
			t.Fatal("accepted invalid config")
		}
	}
	a, err := s.Open(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	w := nb.WriteRequest{ConnectionID: "c", InstanceID: a.InstanceID, Items: []nb.WriteItem{{EventType: "telemetry", Data: []byte(`{"temp":12}`)}}}
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			b, e := s.Open(ctx, r)
			if e != nil || a != b {
				t.Error("handle changed")
			}
			out, _ := s.Write(ctx, w)
			if out[0].AckLevel != nb.AckDestinationAcked {
				t.Error(out)
			}
		}()
	}
	wg.Wait()
	if calls != 1 || f.count != 20 {
		t.Fatal(calls, f.count)
	}
	f.err = errors.New("lost")
	w.Items[0].EventType = "attribute"
	out, _ := s.Write(ctx, w)
	if out[0].Status != nb.StatusUnknown || *out[0].SafeToRetry {
		t.Fatal(out)
	}
	s.Close(ctx, a.InstanceID)
	out, _ = s.Write(ctx, w)
	if out[0].Status != nb.StatusRetryable {
		t.Fatal(out)
	}
}
