package servicecredential

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os/exec"
	"path/filepath"
	"regexp"
	"time"
)

// This private review transport is created only by the deployment authority.
// The interpreter, script, its imports and venv MUST be installed in a
// trusted, immutable operator-controlled tree before any deployment. The
// path is never accepted from an HTTP, plugin, or tenant request. No route or
// automatic deployment is provided here.
type hapProcessTransport struct {
	python string
	script string
}

func newHAPProcessTransport(python, script string) (*hapProcessTransport, error) {
	if !filepath.IsAbs(python) || filepath.Clean(python) != python ||
		!filepath.IsAbs(script) || filepath.Clean(script) != script {
		return nil, ErrInvalid
	}
	return &hapProcessTransport{python, script}, nil
}

var hapPINShape = regexp.MustCompile(`^[0-9]{3}-[0-9]{2}-[0-9]{3}$`)

// A result is capped before allocation beyond the protocol limit, not after.
// Excess output fails the operation; the process remains deadline-bounded.
type hapLimitedBuffer struct{ bytes.Buffer }

func (b *hapLimitedBuffer) Write(p []byte) (int, error) {
	if len(p) > 8192-b.Len() {
		return 0, ErrInvalid
	}
	return b.Buffer.Write(p)
}

func (p *hapProcessTransport) invoke(ctx context.Context, request any, result any) error {
	if p == nil || ctx == nil || ctx.Err() != nil {
		return ErrDenied
	}
	body, e := json.Marshal(request)
	if e != nil || len(body) > 8192 {
		return ErrInvalid
	}
	defer clear(body)
	op, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	cmd := exec.CommandContext(op, p.python, "-I", "-B", p.script)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C.UTF-8", "PYTHONUNBUFFERED=1"}
	cmd.Stdin = bytes.NewReader(body)
	cmd.Stderr = io.Discard
	var out hapLimitedBuffer
	defer func() { clear(out.Bytes()) }()
	cmd.Stdout = &out
	cmd.WaitDelay = time.Second
	if e = cmd.Run(); e != nil || op.Err() != nil || strictJSON(out.Bytes(), result) != nil {
		return ErrUnavailable
	}
	return nil
}

type hapProcessTarget struct {
	Operation   string `json:"operation"`
	IP          string `json:"ip"`
	Port        uint16 `json:"port"`
	AccessoryID string `json:"accessory_id"`
	AID         uint16 `json:"aid"`
}

func processTarget(op string, t HAPTarget) hapProcessTarget {
	return hapProcessTarget{op, t.IP.String(), t.Port, t.AccessoryID, t.AID}
}

// enroll is for an already-authorized, one-shot owner's physical PIN;
// the broker atomically encrypts the returned validated record. PINs/keys
// never go into process arguments, environment, logs, or public responses.
func (p *hapProcessTransport) enroll(ctx context.Context, t HAPTarget, pin string) ([]byte, error) {
	if !t.valid() || !hapPINShape.MatchString(pin) {
		return nil, ErrInvalid
	}
	req := struct {
		hapProcessTarget
		PIN string `json:"pin"`
	}{processTarget("enroll", t), pin}
	var reply struct {
		Record   json.RawMessage `json:"record"`
		Verified bool            `json:"verified"`
	}
	if e := p.invoke(ctx, req, &reply); e != nil || !reply.Verified ||
		ValidateHAPRecord(reply.Record, t.IP, t.Port, t.AccessoryID) != nil {
		clear(reply.Record)
		return nil, ErrUnavailable
	}
	return reply.Record, nil
}

func (p *hapProcessTransport) read(ctx context.Context, t HAPTarget, record []byte) (hapLightReading, error) {
	if !t.valid() || ValidateHAPRecord(record, t.IP, t.Port, t.AccessoryID) != nil {
		return hapLightReading{}, ErrDenied
	}
	req := struct {
		hapProcessTarget
		Record json.RawMessage `json:"record"`
	}{processTarget("read", t), record}
	var reply struct {
		On         *bool  `json:"on"`
		Brightness *uint8 `json:"brightness"`
		Encrypted  bool   `json:"encrypted"`
	}
	if e := p.invoke(ctx, req, &reply); e != nil || reply.On == nil || !reply.Encrypted ||
		(reply.Brightness != nil && *reply.Brightness > 100) {
		return hapLightReading{}, ErrUnavailable
	}
	return hapLightReading{On: *reply.On, Brightness: reply.Brightness}, nil
}
