package servicecredential

import (
	"context"
	"net/netip"
	"strings"
	"testing"
)

func TestHAPProcessTransportBoundary(t *testing.T) {
	if _, e := newHAPProcessTransport("python", "/tmp/transport.py"); e == nil {
		t.Fatal("relative interpreter")
	}
	if _, e := newHAPProcessTransport("/usr/bin/python", "relative"); e == nil {
		t.Fatal("relative script")
	}
	if _, e := newHAPProcessTransport("/usr/bin/python", "/tmp/../tmp/transport.py"); e == nil {
		t.Fatal("unclean script")
	}
	p, e := newHAPProcessTransport("/nonexistent/python", "/nonexistent/transport.py")
	if e != nil {
		t.Fatal("absolute fixture")
	}
	target := HAPTarget{netip.MustParseAddr("192.168.1.9"), 51245, "AA:BB:CC:DD:EE:FF", 2}
	if got, e := p.enroll(context.Background(), target, "wrong"); e != ErrInvalid || got != nil {
		t.Fatal("invalid PIN not denied")
	}
	if got, e := p.read(context.Background(), target, []byte("{}")); e != ErrDenied || got.On || got.Brightness != nil {
		t.Fatal("invalid record not denied")
	}
	bad := target
	bad.IP = netip.MustParseAddr("8.8.8.8")
	if got, e := p.enroll(context.Background(), bad, "123-45-678"); e != ErrInvalid || got != nil {
		t.Fatal("invalid endpoint not denied")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if e := p.invoke(ctx, map[string]string{}, new(map[string]string)); e != ErrDenied {
		t.Fatal("cancel not honored")
	}
	var buf hapLimitedBuffer
	if n, e := buf.Write([]byte(strings.Repeat("x", 8192))); e != nil || n != 8192 {
		t.Fatal("limit below boundary")
	}
	if n, e := buf.Write([]byte("x")); e != ErrInvalid || n != 0 || buf.Len() != 8192 {
		t.Fatal("limit not enforced")
	}
}
