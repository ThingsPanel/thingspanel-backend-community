package plugininstall

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func intentReadbackFixture() (ExpectedPrepareIntentReadback, PrepareIntentReadbackReceipt) {
	p := proofFixture()
	p.Version = "2.0.0"
	q := PrepareIntentReadbackRequest{SelectedReservationRequest{SignedEntryReservationCapability, "fixture-host", p.PluginID, p.ServiceIdentifier, "fixture-op", 4, 5, "fixture-key", p}, "prepare", "sha256:" + strings.Repeat("a", 64), "fixture-identity", strings.Repeat("b", 64)}
	receipt := PrepareIntentReadbackReceipt{q, "intent-only", strings.Repeat("c", 64), prepareIntentName(q.Reservation), ""}
	receipt.ReceiptSHA256 = receipt.digest()
	return ExpectedPrepareIntentReadback{q, receipt.OldIdentitySHA256, receipt.ReceiptSHA256}, receipt
}
func intentResponse(r PrepareIntentReadbackReceipt) []byte {
	b, _ := json.Marshal(prepareIntentReadbackResponse{true, PrepareIntentReadbackCapability, r})
	return b
}
func assertIntentRequest(t *testing.T, r *http.Request, e ExpectedPrepareIntentReadback, token string) bool {
	t.Helper()
	want, _ := json.Marshal(prepareIntentReadbackWire{PrepareIntentReadbackCapability, e.Request, e.ReceiptSHA256})
	raw, err := io.ReadAll(io.LimitReader(r.Body, 65537))
	if err != nil || r.Method != "POST" || r.URL.Path != "/v1/status" || r.Host != "agent" || r.Header.Get("Authorization") != "Bearer "+token || r.Header.Get("Content-Type") != "application/json" || !bytes.Equal(raw, want) {
		t.Error("not exact private intent query")
		return false
	}
	return true
}
func TestPrepareIntentExactUnixBearerRotationAndTrustedDigest(t *testing.T) {
	e, r := intentReadbackFixture()
	var calls atomic.Int32
	f := newCurrentSocketFixture(t, func(w http.ResponseWriter, req *http.Request) {
		n := calls.Add(1)
		token := "fixture-bearer-1"
		if n == 2 {
			token = "fixture-bearer-2"
		}
		if !assertIntentRequest(t, req, e, token) {
			w.WriteHeader(401)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write(intentResponse(r))
	})
	for i := 0; i < 2; i++ {
		if i == 1 {
			if err := os.WriteFile(f.tokenPath, []byte("fixture-bearer-2\n"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		got, err := f.agent.ReadPrepareIntent(context.Background(), e)
		if err != nil || got != r {
			t.Fatal("exact historical intent read failed", err)
		}
	}
	for _, bad := range []ExpectedPrepareIntentReadback{
		{Request: e.Request, OldIdentitySHA256: e.OldIdentitySHA256},
		{Request: e.Request, OldIdentitySHA256: e.OldIdentitySHA256, ReceiptSHA256: strings.Repeat("d", 64)},
		{Request: e.Request, OldIdentitySHA256: strings.Repeat("d", 64), ReceiptSHA256: e.ReceiptSHA256},
	} {
		if got, err := f.agent.ReadPrepareIntent(context.Background(), bad); err == nil || got != (PrepareIntentReadbackReceipt{}) {
			t.Fatal("untrusted expectation accepted")
		}
	}
	wrong := e
	wrong.Request.IdentityRecordID = ""
	if _, err := f.agent.ReadPrepareIntent(context.Background(), wrong); err == nil {
		t.Fatal("missing identity accepted")
	}
	wrong = e
	wrong.Request.AuthorityContextSHA256 = ""
	if _, err := f.agent.ReadPrepareIntent(context.Background(), wrong); err == nil {
		t.Fatal("missing authority context accepted")
	}
	if err := os.Remove(f.tokenPath); err != nil {
		t.Fatal(err)
	}
	if _, err := f.agent.ReadPrepareIntent(context.Background(), e); !errors.Is(err, ErrAgentOffline) {
		t.Fatal("missing bearer not denied", err)
	}
	if err := os.WriteFile(f.tokenPath, []byte("invalid token"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := f.agent.ReadPrepareIntent(context.Background(), e); !errors.Is(err, ErrAgentOffline) {
		t.Fatal("malformed bearer not denied", err)
	}
	if calls.Load() != 2 {
		t.Fatal("invalid expectation/bearer emitted a request")
	}
}
func TestPrepareIntentRejectsAlteredResponseAndNoFallback(t *testing.T) {
	e, r := intentReadbackFixture()
	good := intentResponse(r)
	wrong := r
	wrong.State = "completed"
	wrong.ReceiptSHA256 = wrong.digest()
	swapped := r
	swapped.Request.IdentityRecordID = "different-identity"
	swapped.ReceiptSHA256 = swapped.digest()
	differentOld := r
	differentOld.OldIdentitySHA256 = strings.Repeat("d", 64)
	differentOld.ReceiptSHA256 = differentOld.digest()
	cases := []struct {
		name   string
		body   []byte
		status int
		media  string
	}{
		{"old-status", []byte(`{"ok":true}`), 200, "application/json"},
		{"wrong-capability", bytes.Replace(good, []byte(PrepareIntentReadbackCapability), []byte("other"), 1), 200, "application/json"},
		{"duplicate", bytes.Replace(good, []byte(`"ok":true`), []byte(`"ok":true,"ok":true`), 1), 200, "application/json"},
		{"case-alias", bytes.Replace(good, []byte(`"identity_record_id"`), []byte(`"Identity_Record_ID"`), 1), 200, "application/json"},
		{"nested-duplicate", bytes.Replace(good, []byte(`"phase":"prepare"`), []byte(`"phase":"prepare","phase":"prepare"`), 1), 200, "application/json"},
		{"extra", bytes.Replace(good, []byte(`"state":"intent-only"`), []byte(`"state":"intent-only","effect":true`), 1), 200, "application/json"},
		{"null", bytes.Replace(good, []byte(`"state":"intent-only"`), []byte(`"state":null`), 1), 200, "application/json"},
		{"trailing", append(append([]byte{}, good...), []byte("{}")...), 200, "application/json"},
		{"malformed", []byte("{"), 200, "application/json"},
		{"wrong-state", intentResponse(wrong), 200, "application/json"},
		{"different-valid-recomputed-receipt", intentResponse(swapped), 200, "application/json"},
		{"different-old-identity", intentResponse(differentOld), 200, "application/json"},
		{"wrong-receipt", bytes.Replace(good, []byte(r.ReceiptSHA256), []byte(strings.Repeat("e", 64)), 1), 200, "application/json"},
		{"wrong-container", bytes.Replace(good, []byte(r.ContainerName), []byte("unexpected"), 1), 200, "application/json"},
		{"wrong-content-type", good, 200, "text/plain"},
		{"too-large", bytes.Repeat([]byte("x"), 65537), 200, "application/json"},
		{"wrong-bearer", nil, 401, "application/json"}, {"bad-request", nil, 400, "application/json"}, {"unsupported404", nil, 404, "application/json"}, {"unsupported405", nil, 405, "application/json"}, {"mismatch409", nil, 409, "application/json"}, {"server-error", nil, 503, "application/json"}, {"redirect", nil, 307, "application/json"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var count atomic.Int32
			f := newCurrentSocketFixture(t, func(w http.ResponseWriter, req *http.Request) {
				count.Add(1)
				if !assertIntentRequest(t, req, e, "fixture-bearer-1") {
					w.WriteHeader(401)
					return
				}
				w.Header().Set("Content-Type", tc.media)
				w.Header().Set("Location", "/v1/status")
				w.WriteHeader(tc.status)
				w.Write(tc.body)
			})
			got, err := f.agent.ReadPrepareIntent(context.Background(), e)
			if err == nil || got != (PrepareIntentReadbackReceipt{}) || count.Load() != 1 {
				t.Fatal("invalid response accepted or fallback occurred")
			}
		})
	}
}
func TestPrepareIntentTimeoutNoEffect(t *testing.T) {
	e, _ := intentReadbackFixture()
	f := newCurrentSocketFixture(t, func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel()
	if got, err := f.agent.ReadPrepareIntent(ctx, e); !errors.Is(err, ErrAgentOffline) || got != (PrepareIntentReadbackReceipt{}) {
		t.Fatal("timeout not denied", err)
	}
}
