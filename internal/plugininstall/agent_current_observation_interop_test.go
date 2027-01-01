package plugininstall

// Opt-in cross-process fixture. The responder must be the reviewed Agent
// Service.Handler with synthetic selected state inside the same disposable
// network-none Linux container. Never accept a user or production socket.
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

func TestCurrentObservationAgentServiceInterop(t *testing.T) {
	if os.Getenv("TP_TEST_INTEROP_LOCAL") != "isolated-container" {
		t.Skip("isolated actual Agent Service.Handler fixture required")
	}
	const dir = "/tmp/tp819-interop"
	if os.Getenv("TP_TEST_INTEROP_DIR") != dir {
		t.Fatal("refusing non-fixture directory")
	}
	check := func(path string, kind os.FileMode, mode os.FileMode) {
		t.Helper()
		v, err := os.Lstat(path)
		if err != nil || v.Mode().Type() != kind || v.Mode().Perm() != mode {
			t.Fatal("invalid fixture file type or permission")
		}
	}
	check(dir, os.ModeDir, 0700)
	socket, tokenPath, fixturePath := filepath.Join(dir, "agent.sock"), filepath.Join(dir, "agent-token"), filepath.Join(dir, "fixture.json")
	check(socket, os.ModeSocket, 0600)
	legacySocket := filepath.Join(dir, "legacy.sock")
	check(legacySocket, os.ModeSocket, 0600)
	check(tokenPath, 0, 0600)
	check(fixturePath, 0, 0600)
	token, err := os.ReadFile(tokenPath)
	if err != nil || len(token) > 256 || !strings.HasPrefix(strings.TrimSpace(string(token)), "tp819-interop-fixture-") {
		t.Fatal("refusing non-synthetic bearer")
	}
	raw, err := os.ReadFile(fixturePath)
	if err != nil || len(raw) > 16384 || uniqueSelectionJSON(raw) != nil {
		t.Fatal("invalid synthetic fixture")
	}
	var fixture struct {
		Query       CurrentSelectionQuery       `json:"query"`
		Expected    CurrentSelectionObservation `json:"expected"`
		LegacyQuery CurrentSelectionQuery       `json:"legacy_query"`
	}
	d := json.NewDecoder(strings.NewReader(string(raw)))
	d.DisallowUnknownFields()
	if d.Decode(&fixture) != nil || !validCurrentSelectionQuery(fixture.Query) || !validCurrentSelectionQuery(fixture.LegacyQuery) || fixture.Expected.CurrentSelectionQuery != fixture.Query ||
		!selectionHex.MatchString(fixture.Expected.ContainerID) || !validPreparationSHA(fixture.Expected.PreparationSHA256) || !selectionHex.MatchString(fixture.Expected.IdentitySHA256) {
		t.Fatal("invalid actual Agent expected reference")
	}
	readToken := func() (string, error) { b, e := os.ReadFile(tokenPath); return strings.TrimSpace(string(b)), e }
	a := NewUnixAgent(socket, readToken)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	verify := func() {
		t.Helper()
		cap, obs, err := a.ObserveAuthenticatedCurrentSelection(ctx, fixture.Query)
		if err != nil || cap != CurrentSelectionObservationCapability || obs != fixture.Expected {
			t.Fatal("exact actual Agent reply mismatch", err)
		}
	}
	deny := func(a *UnixAgent, q CurrentSelectionQuery, want error) {
		t.Helper()
		cap, obs, err := a.ObserveAuthenticatedCurrentSelection(ctx, q)
		if !errors.Is(err, want) || cap != "" || obs != (CurrentSelectionObservation{}) {
			t.Fatal("actual Agent denial mismatch", err)
		}
	}
	verify()
	deny(NewUnixAgent(socket, func() (string, error) { return "tp819-interop-fixture-wrong", nil }), fixture.Query, ErrAgentRejected)
	deny(NewUnixAgent(socket, func() (string, error) { return "", nil }), fixture.Query, ErrAgentOffline)
	for _, q := range []CurrentSelectionQuery{
		func() CurrentSelectionQuery { v := fixture.Query; v.HostID += "-wrong"; return v }(),
		func() CurrentSelectionQuery { v := fixture.Query; v.RequestKey += "-wrong"; return v }(),
		func() CurrentSelectionQuery { v := fixture.Query; v.GrantID += "-wrong"; return v }(),
		func() CurrentSelectionQuery { v := fixture.Query; v.Generation++; return v }(),
		func() CurrentSelectionQuery {
			v := fixture.Query
			v.Proof.EntrySHA256 = strings.Repeat("0", 64)
			if v.Proof.EntrySHA256 == fixture.Query.Proof.EntrySHA256 {
				v.Proof.EntrySHA256 = strings.Repeat("1", 64)
			}
			return v
		}(),
	} {
		deny(a, q, ErrAgentConflict)
	}
	deny(NewUnixAgent(legacySocket, readToken), fixture.LegacyQuery, ErrAgentConflict)
	verify()
	t.Log("PASS actual Agent Service.Handler private Unix capability negotiation and exact observation; wrong bearer/host/request/grant/generation/signed proof and real legacy without persisted proof denied, valid observation unchanged")
}
