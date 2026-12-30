package plugininstall

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type currentSocketFixture struct {
	agent     *UnixAgent
	tokenPath string
}

func newCurrentSocketFixture(t *testing.T, handler http.HandlerFunc) currentSocketFixture {
	t.Helper()
	dir, err := os.MkdirTemp("", "tpobs-")
	if err != nil {
		t.Fatal(err)
	}
	// Darwin temp paths can exceed Unix socket sockaddr length.
	if len(filepath.Join(dir, "s")) >= 100 {
		os.RemoveAll(dir)
		dir, err = os.MkdirTemp("/tmp", "tpobs-")
		if err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err = os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(dir, "s")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Chmod(socket, 0600); err != nil {
		_ = ln.Close()
		t.Fatal(err)
	}
	srv := &http.Server{Handler: handler, ReadHeaderTimeout: time.Second}
	done := make(chan struct{})
	go func() { defer close(done); _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close(); <-done })
	path := filepath.Join(dir, "token")
	if err = os.WriteFile(path, []byte("fixture-bearer-1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	a := NewUnixAgent(socket, func() (string, error) { b, e := os.ReadFile(path); return strings.TrimSpace(string(b)), e })
	return currentSocketFixture{a, path}
}
func currentQueryFixture() CurrentSelectionQuery {
	p := proofFixture()
	p.Version = "2.0.0"
	return CurrentSelectionQuery{"fixture-host", p.PluginID, "fixture-request", "fixture-grant", 5, p}
}
func currentObservationFixture(q CurrentSelectionQuery) CurrentSelectionObservation {
	return CurrentSelectionObservation{q, strings.Repeat("a", 64), "sha256:" + strings.Repeat("b", 64), strings.Repeat("c", 64)}
}
func currentResponse(q CurrentSelectionQuery) []byte {
	b, _ := json.Marshal(currentSelectionStatusResponse{true, CurrentSelectionObservationCapability, currentObservationFixture(q)})
	return b
}
func assertCurrentReq(t *testing.T, r *http.Request, q CurrentSelectionQuery, wantToken string) bool {
	t.Helper()
	if r.Method != "POST" || r.URL.Path != "/v1/status" || r.Host != "agent" || r.Header.Get("Authorization") != "Bearer "+wantToken || r.Header.Get("Content-Type") != "application/json" {
		t.Error("unexpected private request")
		return false
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 65537))
	want, _ := json.Marshal(currentSelectionStatusRequest{CurrentSelectionObservationCapability, q})
	if err != nil || !bytes.Equal(raw, want) {
		t.Error("request not exact or extra fields")
		return false
	}
	return true
}
func TestCurrentObservationActualUnixSocketBearerRotationAndAbsence(t *testing.T) {
	q := currentQueryFixture()
	var n atomic.Int32
	f := newCurrentSocketFixture(t, func(w http.ResponseWriter, r *http.Request) {
		v := n.Add(1)
		token := "fixture-bearer-1"
		if v == 2 {
			token = "fixture-bearer-2"
		}
		if !assertCurrentReq(t, r, q, token) {
			w.WriteHeader(401)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(currentResponse(q))
	})
	for i := 0; i < 2; i++ {
		if i == 1 {
			if err := os.WriteFile(f.tokenPath, []byte("fixture-bearer-2\n"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		cap, obs, err := f.agent.ObserveAuthenticatedCurrentSelection(context.Background(), q)
		if err != nil || cap != CurrentSelectionObservationCapability || obs != currentObservationFixture(q) {
			t.Fatal("exact authenticated observation failed", err)
		}
	}
	if err := os.Remove(f.tokenPath); err != nil {
		t.Fatal(err)
	}
	if cap, obs, err := f.agent.ObserveAuthenticatedCurrentSelection(context.Background(), q); !errors.Is(err, ErrAgentOffline) || cap != "" || obs != (CurrentSelectionObservation{}) || n.Load() != 2 {
		t.Fatal("absent token reached server")
	}
	for _, bad := range []string{"", "\n", "fixture bad", "bad\rvalue", "坏"} {
		if err := os.WriteFile(f.tokenPath, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := f.agent.ObserveAuthenticatedCurrentSelection(context.Background(), q); !errors.Is(err, ErrAgentOffline) || n.Load() != 2 {
			t.Fatal("invalid token reached socket")
		}
	}
}
func TestCurrentObservationActualUnixSocketStrictResponse(t *testing.T) {
	q := currentQueryFixture()
	good := currentResponse(q)
	type item struct {
		name   string
		status int
		ctype  string
		body   []byte
		want   error
	}
	changed := func(change func(*CurrentSelectionObservation)) []byte {
		v := currentObservationFixture(q)
		change(&v)
		b, _ := json.Marshal(currentSelectionStatusResponse{true, CurrentSelectionObservationCapability, v})
		return b
	}
	bad := []item{
		{"legacy success", 200, "application/json", []byte(`{"ok":true,"activation":{"started":true}}`), ErrAgentSelectionMismatch},
		{"legacy rejects explicit", 400, "application/json", []byte(`{"error":"unknown capability private fixture"}`), ErrAgentRejected},
		{"missing route", 404, "text/plain", nil, ErrAgentSelectionUnsupported},
		{"method unsupported", 405, "text/plain", nil, ErrAgentSelectionUnsupported},
		{"unauthorized", 401, "application/json", []byte(`{"error":"private fixture"}`), ErrAgentRejected},
		{"forbidden", 403, "application/json", nil, ErrAgentRejected},
		{"conflict", 409, "application/json", nil, ErrAgentConflict},
		{"offline", 503, "application/json", nil, ErrAgentOffline},
		{"redirect", 302, "text/plain", nil, ErrAgentRejected},
		{"wrong type", 200, "text/html", good, ErrAgentSelectionMismatch},
		{"bad json", 200, "application/json", []byte("{"), ErrAgentSelectionMismatch},
		{"oversized", 200, "application/json", bytes.Repeat([]byte(" "), 65537), ErrAgentSelectionMismatch},
		{"trailing", 200, "application/json", append(append([]byte{}, good...), []byte("{}")...), ErrAgentSelectionMismatch},
		{"wrong cap", 200, "application/json", bytes.Replace(good, []byte(CurrentSelectionObservationCapability), []byte("other"), 1), ErrAgentSelectionMismatch},
		{"false ok", 200, "application/json", bytes.Replace(good, []byte(`"ok":true`), []byte(`"ok":false`), 1), ErrAgentSelectionMismatch},
		{"duplicate alias", 200, "application/json", bytes.Replace(good, []byte(`"ok":true`), []byte(`"ok":true,"OK":true`), 1), ErrAgentSelectionMismatch},
		{"case alias", 200, "application/json", bytes.Replace(good, []byte(`"host_id":`), []byte(`"Host_id":`), 1), ErrAgentSelectionMismatch},
		{"proof case alias", 200, "application/json", bytes.Replace(good, []byte(`"entry_sha256":`), []byte(`"Entry_sha256":`), 1), ErrAgentSelectionMismatch},
		{"extra root", 200, "application/json", bytes.Replace(good, []byte(`"ok":true`), []byte(`"ok":true,"extra":true`), 1), ErrAgentSelectionMismatch},
		{"extra observation", 200, "application/json", bytes.Replace(good, []byte(`"host_id":`), []byte(`"tenant":"claimed","host_id":`), 1), ErrAgentSelectionMismatch},
		{"extra proof", 200, "application/json", bytes.Replace(good, []byte(`"entry_sha256":`), []byte(`"extra":true,"entry_sha256":`), 1), ErrAgentSelectionMismatch},
		{"missing field", 200, "application/json", bytes.Replace(good, []byte(`"grant_id":"fixture-grant",`), nil, 1), ErrAgentSelectionMismatch},
		{"null field", 200, "application/json", bytes.Replace(good, []byte(`"grant_id":"fixture-grant"`), []byte(`"grant_id":null`), 1), ErrAgentSelectionMismatch},
		{"wrong host", 200, "application/json", changed(func(v *CurrentSelectionObservation) { v.HostID = "other" }), ErrAgentSelectionMismatch},
		{"wrong instance", 200, "application/json", changed(func(v *CurrentSelectionObservation) { v.Instance = "other" }), ErrAgentSelectionMismatch},
		{"wrong request", 200, "application/json", changed(func(v *CurrentSelectionObservation) { v.RequestKey = "other" }), ErrAgentSelectionMismatch},
		{"wrong grant", 200, "application/json", changed(func(v *CurrentSelectionObservation) { v.GrantID = "other" }), ErrAgentSelectionMismatch},
		{"wrong generation", 200, "application/json", changed(func(v *CurrentSelectionObservation) { v.Generation++ }), ErrAgentSelectionMismatch},
		{"wrong proof", 200, "application/json", changed(func(v *CurrentSelectionObservation) { v.Proof.EntrySHA256 = strings.Repeat("d", 64) }), ErrAgentSelectionMismatch},
		{"wrong image proof", 200, "application/json", changed(func(v *CurrentSelectionObservation) { v.Proof.ImageID = "sha256:" + strings.Repeat("e", 64) }), ErrAgentSelectionMismatch},
		{"bad container", 200, "application/json", changed(func(v *CurrentSelectionObservation) { v.ContainerID = "bad" }), ErrAgentSelectionMismatch},
		{"bad preparation", 200, "application/json", changed(func(v *CurrentSelectionObservation) { v.PreparationSHA256 = strings.Repeat("d", 64) }), ErrAgentSelectionMismatch},
		{"bad identity", 200, "application/json", changed(func(v *CurrentSelectionObservation) { v.IdentitySHA256 = strings.Repeat("D", 64) }), ErrAgentSelectionMismatch},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			var n atomic.Int32
			f := newCurrentSocketFixture(t, func(w http.ResponseWriter, r *http.Request) {
				n.Add(1)
				if !assertCurrentReq(t, r, q, "fixture-bearer-1") {
					w.WriteHeader(401)
					return
				}
				w.Header().Set("Content-Type", tc.ctype)
				if tc.status == 302 {
					w.Header().Set("Location", "http://agent/legacy")
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write(tc.body)
			})
			cap, obs, err := f.agent.ObserveAuthenticatedCurrentSelection(context.Background(), q)
			if !errors.Is(err, tc.want) || cap != "" || obs != (CurrentSelectionObservation{}) || n.Load() != 1 || strings.Contains(err.Error(), "private fixture") {
				t.Fatal("invalid response not refused exactly", err)
			}
		})
	}
}
func TestCurrentObservationActualUnixSocketTimeoutAndInvalidQuery(t *testing.T) {
	q := currentQueryFixture()
	var n atomic.Int32
	entered := make(chan struct{})
	f := newCurrentSocketFixture(t, func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		if !assertCurrentReq(t, r, q, "fixture-bearer-1") {
			w.WriteHeader(401)
			return
		}
		close(entered)
		<-r.Context().Done()
	})
	for _, bad := range []CurrentSelectionQuery{
		func() CurrentSelectionQuery { v := q; v.HostID = " bad"; return v }(),
		func() CurrentSelectionQuery { v := q; v.GrantID = "bad/key"; return v }(),
		func() CurrentSelectionQuery { v := q; v.Generation = 0; return v }(),
		func() CurrentSelectionQuery { v := q; v.Instance = "other"; return v }(),
		func() CurrentSelectionQuery { v := q; v.Proof.EntrySHA256 = "bad"; return v }(),
	} {
		if _, _, err := f.agent.ObserveAuthenticatedCurrentSelection(context.Background(), bad); !errors.Is(err, ErrAgentSelectionMismatch) || n.Load() != 0 {
			t.Fatal("bad query reached socket")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if cap, obs, err := f.agent.ObserveAuthenticatedCurrentSelection(ctx, q); !errors.Is(err, ErrAgentOffline) || cap != "" || obs != (CurrentSelectionObservation{}) || n.Load() != 1 {
		t.Fatal("timeout not refused", err)
	}
	select {
	case <-entered:
	default:
		t.Fatal("timeout fixture never reached responder")
	}
}
