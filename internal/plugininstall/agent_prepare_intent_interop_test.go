package plugininstall

// Opt-in actual Agent process in an isolated network-none Linux fixture.
// No production socket, no actual Prepare, no deployment/runtime integration.
import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPrepareIntentActualAgentInterop(t *testing.T) {
	if os.Getenv("TP_TEST_PREPARE_INTENT_INTEROP_LOCAL") != "isolated-container" {
		t.Skip("actual isolated Agent process required")
	}
	const dir = "/tmp/tp819-prepare-intent-interop"
	if os.Getenv("TP_TEST_PREPARE_INTENT_INTEROP_DIR") != dir {
		t.Fatal("refusing non-fixture directory")
	}
	check := func(path string, kind, mode os.FileMode) {
		t.Helper()
		v, err := os.Lstat(path)
		if err != nil || v.Mode().Type() != kind || v.Mode().Perm() != mode {
			t.Fatal("invalid fixture file type or permissions")
		}
	}
	check(dir, os.ModeDir, 0700)
	socket, tokenPath, expectationPath := filepath.Join(dir, "status.sock"), filepath.Join(dir, "token"), filepath.Join(dir, "expectation.json")
	check(socket, os.ModeSocket, 0600)
	check(tokenPath, 0, 0600)
	check(expectationPath, 0, 0600)
	b, err := os.ReadFile(tokenPath)
	if err != nil || len(b) > 256 || !strings.HasPrefix(strings.TrimSpace(string(b)), "tp819-interop-fixture-") {
		t.Fatal("refusing non-synthetic bearer")
	}
	raw, err := os.ReadFile(expectationPath)
	if err != nil || len(raw) > 16384 || uniqueSelectionJSON(raw) != nil {
		t.Fatal("invalid preexisting trusted fixture expectation")
	}
	if _, ok := reservationShape(raw, "request", "old_identity_sha256", "receipt_sha256"); !ok {
		t.Fatal("not exact trusted expectation envelope")
	}
	var f struct {
		Request           PrepareIntentReadbackRequest `json:"request"`
		OldIdentitySHA256 string                       `json:"old_identity_sha256"`
		ReceiptSHA256     string                       `json:"receipt_sha256"`
	}
	d := json.NewDecoder(strings.NewReader(string(raw)))
	d.DisallowUnknownFields()
	if d.Decode(&f) != nil {
		t.Fatal("invalid trusted expectation")
	}
	e := ExpectedPrepareIntentReadback{f.Request, f.OldIdentitySHA256, f.ReceiptSHA256}
	want, ok := e.expected()
	if !ok {
		t.Fatal("actual Agent independently generated prior digest differs")
	}
	token := func() (string, error) { raw, err := os.ReadFile(tokenPath); return strings.TrimSpace(string(raw)), err }
	a := NewUnixAgent(socket, token)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	verify := func() {
		t.Helper()
		got, err := a.ReadPrepareIntent(ctx, e)
		if err != nil || got != want {
			t.Fatal("actual historical intent reply mismatch", err)
		}
	}
	deny := func(client *UnixAgent, q ExpectedPrepareIntentReadback, expected error) {
		t.Helper()
		got, err := client.ReadPrepareIntent(ctx, q)
		if !errors.Is(err, expected) || got != (PrepareIntentReadbackReceipt{}) {
			t.Fatal("actual Agent denial mismatch", err)
		}
	}
	verify()
	deny(NewUnixAgent(socket, func() (string, error) { return "tp819-interop-fixture-wrong", nil }), e, ErrAgentRejected)
	deny(NewUnixAgent(socket, func() (string, error) { return "", nil }), e, ErrAgentOffline)
	// Syntactically consistent but different expected receipt reaches actual
	// Agent. Never derive the positive expectation from a returned response.
	for _, mutate := range []func(*PrepareIntentReadbackRequest){
		func(q *PrepareIntentReadbackRequest) { q.Reservation.HostID += "-wrong" },
		func(q *PrepareIntentReadbackRequest) { q.Reservation.OperationID = "wrong-operation" },
		func(q *PrepareIntentReadbackRequest) { q.Reservation.RequestKey = "wrong-request" },
		func(q *PrepareIntentReadbackRequest) { q.Reservation.OldGeneration++; q.Reservation.TargetGeneration++ },
		func(q *PrepareIntentReadbackRequest) {
			q.Reservation.Selection.EntrySHA256 = strings.Repeat("0", 64)
			if q.Reservation.Selection.EntrySHA256 == e.Request.Reservation.Selection.EntrySHA256 {
				q.Reservation.Selection.EntrySHA256 = strings.Repeat("1", 64)
			}
		},
		func(q *PrepareIntentReadbackRequest) {
			q.PreparationSHA256 = "sha256:" + strings.Repeat("0", 64)
			if q.PreparationSHA256 == e.Request.PreparationSHA256 {
				q.PreparationSHA256 = "sha256:" + strings.Repeat("1", 64)
			}
		},
		func(q *PrepareIntentReadbackRequest) { q.IdentityRecordID = "wrong-record" },
		func(q *PrepareIntentReadbackRequest) {
			q.AuthorityContextSHA256 = strings.Repeat("0", 64)
			if q.AuthorityContextSHA256 == e.Request.AuthorityContextSHA256 {
				q.AuthorityContextSHA256 = strings.Repeat("1", 64)
			}
		},
	} {
		altered := e
		mutate(&altered.Request)
		changed := PrepareIntentReadbackReceipt{altered.Request, "intent-only", altered.OldIdentitySHA256, prepareIntentName(altered.Request.Reservation), ""}
		altered.ReceiptSHA256 = changed.digest()
		deny(a, altered, ErrAgentConflict)
	}
	invalid := e
	invalid.ReceiptSHA256 = ""
	deny(a, invalid, ErrAgentSelectionMismatch)
	verify()
	t.Log("PASS actual independent Agent private Unix exact historical intent and trusted digest; wrong bearer, host/op/key/gen/proof/identity/authority denied; no effect completion")
}
