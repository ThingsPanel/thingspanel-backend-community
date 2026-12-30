package plugininstall

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"gorm.io/gorm"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
)

func reservationFixture(t *testing.T) (*selectionDBFixture, SelectionCAS, SelectedReservationRequest) {
	t.Helper()
	f := newSelectionDB(t, 4)
	p := proofFixture()
	p.Version = "2.0.0"
	rec, err := f.store.beginUnadmitted(context.Background(), f.row.TenantID, makeBegin(f, 0, 4, 5, p))
	if err != nil {
		t.Fatal(err)
	}
	c := cas(rec, 1)
	r, err := f.store.ReservationForPending(context.Background(), f.row.TenantID, c, "fixture-host", "prepare-key")
	if err != nil {
		t.Fatal(err)
	}
	return f, c, r
}
func reservationReceipt(r SelectedReservationRequest) SelectedReservationReceipt {
	now := time.Now().Unix() - 1
	return SelectedReservationReceipt{r, strings.Repeat("e", 64), now, now + 120, false}
}
func reservationResponse(q SelectedReservationReceipt) []byte {
	return selectionJSON(reservationWireResponse{true, SignedEntryReservationCapability, &q})
}
func reservationCapabilityResponse() []byte {
	return selectionJSON(reservationWireResponse{OK: true, Capability: SignedEntryReservationCapability})
}
func verifyReservationRPC(t *testing.T, req *http.Request, want SelectedReservationRequest) {
	t.Helper()
	if req.Method != "POST" || req.URL.Host != "agent" || req.Header.Get("Authorization") != "Bearer fixture-private-agent-token" {
		t.Fatal("invalid RPC")
	}
	raw, err := io.ReadAll(req.Body)
	if err != nil {
		t.Fatal(err)
	}
	if req.URL.Path == "/v1/reservation-capability" {
		if string(raw) != "{}" {
			t.Fatal("capability mutation")
		}
		return
	}
	if !bytes.Equal(raw, selectionJSON(want)) {
		t.Fatal("request changed or contained extra fields")
	}
}
func TestReservationPendingExactRetryRecheckCancel(t *testing.T) {
	ctx := context.Background()
	f, c, r := reservationFixture(t)
	q := reservationReceipt(r)
	var baseline Installation
	if err := f.db.Take(&baseline, "id = ?", f.row.ID).Error; err != nil {
		t.Fatal(err)
	}
	var paths []string
	a := selectionAgent(func(req *http.Request) (*http.Response, error) {
		verifyReservationRPC(t, req, r)
		paths = append(paths, req.URL.Path)
		switch req.URL.Path {
		case "/v1/reservation-capability":
			return selectionResponse(200, reservationCapabilityResponse()), nil
		case "/v1/reserve-selected", "/v1/recheck-selected-reservation":
			return selectionResponse(200, reservationResponse(q)), nil
		case "/v1/cancel-selected-reservation":
			v := q
			v.Cancelled = true
			return selectionResponse(200, reservationResponse(v)), nil
		default:
			t.Fatal("legacy or effect RPC")
			return nil, nil
		}
	})
	for i := 0; i < 2; i++ {
		got, err := f.store.CheckPendingReservation(ctx, a, f.row.TenantID, c, r.HostID, r.RequestKey, nil, false)
		if err != nil || got != q {
			t.Fatalf("reserve/retry %v", err)
		}
	}
	// Reopen actual durable DB before the recheck; no regenerated op/key.
	sqlDB, _ := f.db.DB()
	if err := sqlDB.Close(); err != nil {
		t.Fatal(err)
	}
	f.db = openSelectionTestDB(t, f.path)
	f.store = NewSelectionRepo(func() *gorm.DB { return f.db })
	got, err := f.store.CheckPendingReservation(ctx, a, f.row.TenantID, c, r.HostID, r.RequestKey, &q, false)
	if err != nil || got != q {
		t.Fatalf("recheck %v", err)
	}
	got, err = f.store.CheckPendingReservation(ctx, a, f.row.TenantID, c, r.HostID, r.RequestKey, &q, true)
	expected := q
	expected.Cancelled = true
	if err != nil || got != expected {
		t.Fatalf("cancel %v", err)
	}
	if !reflect.DeepEqual(paths, []string{"/v1/reservation-capability", "/v1/reserve-selected", "/v1/reservation-capability", "/v1/reserve-selected", "/v1/reservation-capability", "/v1/recheck-selected-reservation", "/v1/reservation-capability", "/v1/cancel-selected-reservation"}) {
		t.Fatal(paths)
	}
	// Agent cancellation is not an applied receipt, nor does the helper clear
	// durable CE intent. A trusted owner coordinator must reconcile separately.
	s := mustSnapshot(t, f)
	if s.Pending == nil || s.Pending.ID != c.SelectionID || s.Revision != 1 || s.Active != nil || s.InstallationGeneration != 4 || countRows(t, f.db, &selectionRecord{}) != 1 {
		t.Fatal("DB mutated")
	}
	var old Installation
	if err := f.db.Take(&old, "id = ?", f.row.ID).Error; err != nil || !reflect.DeepEqual(old, baseline) {
		t.Fatal("legacy row mutated")
	}
	n := len(paths)
	if _, err = f.store.CheckPendingReservation(ctx, a, f.row.TenantID, c, r.HostID, r.RequestKey, &got, false); !errors.Is(err, ErrAgentSelectionMismatch) || len(paths) != n {
		t.Fatal("cancelled reused")
	}
}

func TestReservationRejectsInvalidPendingBeforeRPC(t *testing.T) {
	ctx := context.Background()
	f, c, r := reservationFixture(t)
	q := reservationReceipt(r)
	n := 0
	a := selectionAgent(func(*http.Request) (*http.Response, error) { n++; return nil, errors.New("unexpected") })
	for _, tc := range []struct {
		name, tenant, host, key string
		c                       SelectionCAS
		prior                   *SelectedReservationReceipt
		cancel                  bool
	}{
		{"foreign", "other", r.HostID, r.RequestKey, c, nil, false},
		{"wrong op", f.row.TenantID, r.HostID, r.RequestKey, func() SelectionCAS { v := c; v.OperationID = f.row.OpID; return v }(), nil, false},
		{"stale revision", f.row.TenantID, r.HostID, r.RequestKey, func() SelectionCAS { v := c; v.ExpectedRevision = 0; return v }(), nil, false},
		{"wrong proof", f.row.TenantID, r.HostID, r.RequestKey, func() SelectionCAS { v := c; v.ProofSHA256 = strings.Repeat("a", 64); return v }(), nil, false},
		{"wrong target", f.row.TenantID, r.HostID, r.RequestKey, func() SelectionCAS { v := c; v.Generation++; return v }(), nil, false},
		{"bad host", f.row.TenantID, " fixture", r.RequestKey, c, nil, false},
		{"bad key", f.row.TenantID, r.HostID, "bad/key", c, nil, false},
		{"prior foreign host", f.row.TenantID, "other", r.RequestKey, c, &q, false},
		{"prior wrong key", f.row.TenantID, r.HostID, "different", c, &q, false},
		{"cancel without receipt", f.row.TenantID, r.HostID, r.RequestKey, c, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := f.store.CheckPendingReservation(ctx, a, tc.tenant, tc.c, tc.host, tc.key, tc.prior, tc.cancel); err == nil {
				t.Fatal("accepted invalid")
			}
		})
	}
	if n != 0 {
		t.Fatal("invalid intent reached Agent")
	}
	if _, err := f.store.CheckPendingReservation(ctx, newFakeAgent(), f.row.TenantID, c, r.HostID, r.RequestKey, nil, false); !errors.Is(err, ErrAgentSelectionUnsupported) {
		t.Fatal(err)
	}
	if _, err := f.store.CancelPending(ctx, f.row.TenantID, c); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.CheckPendingReservation(ctx, a, f.row.TenantID, c, r.HostID, r.RequestKey, nil, false); err == nil || n != 0 {
		t.Fatal("cancelled DB operation reached Agent")
	}
}
func TestReservationRPCFailClosed(t *testing.T) {
	_, _, r := reservationFixture(t)
	q := reservationReceipt(r)
	valid := reservationResponse(q)
	type item struct {
		name string
		body []byte
	}
	cases := []item{
		{"unknown", bytes.Replace(valid, []byte(`"cancelled":false`), []byte(`"cancelled":false,"extra":true`), 1)},
		{"missing", bytes.Replace(valid, []byte(`,"cancelled":false`), nil, 1)},
		{"null", bytes.Replace(valid, []byte(`"cancelled":false`), []byte(`"cancelled":null`), 1)},
		{"case", bytes.Replace(valid, []byte(`"host_id":`), []byte(`"Host_id":`), 1)},
		{"duplicate", bytes.Replace(valid, []byte(`"host_id":`), []byte(`"HOST_ID":"fixture-host","host_id":`), 1)},
		{"proof case", bytes.Replace(valid, []byte(`"entry_sha256":`), []byte(`"Entry_sha256":`), 1)},
		{"trailing", append(append([]byte{}, valid...), []byte("{}")...)},
		{"wrong capability", bytes.Replace(valid, []byte(SignedEntryReservationCapability), []byte("unsupported"), 1)},
		{"wrong host", reservationResponse(func() SelectedReservationReceipt { v := q; v.Request.HostID = "other"; return v }())},
		{"wrong op", reservationResponse(func() SelectedReservationReceipt { v := q; v.Request.OperationID = "other"; return v }())},
		{"wrong old", reservationResponse(func() SelectedReservationReceipt { v := q; v.Request.OldGeneration++; return v }())},
		{"wrong target", reservationResponse(func() SelectedReservationReceipt { v := q; v.Request.TargetGeneration++; return v }())},
		{"wrong instance", reservationResponse(func() SelectedReservationReceipt { v := q; v.Request.Instance = "other"; return v }())},
		{"wrong service", reservationResponse(func() SelectedReservationReceipt { v := q; v.Request.ServiceIdentifier = "other"; return v }())},
		{"wrong key", reservationResponse(func() SelectedReservationReceipt { v := q; v.Request.RequestKey = "other"; return v }())},
		{"wrong signed proof", reservationResponse(func() SelectedReservationReceipt {
			v := q
			v.Request.Selection.EntrySHA256 = strings.Repeat("1", 64)
			return v
		}())},
		{"bad fingerprint", reservationResponse(func() SelectedReservationReceipt { v := q; v.OldIdentitySHA256 = "invalid"; return v }())},
		{"expired", reservationResponse(func() SelectedReservationReceipt { v := q; v.CreatedUnix -= 200; v.ExpiresUnix -= 200; return v }())},
		{"future", reservationResponse(func() SelectedReservationReceipt { v := q; v.CreatedUnix += 10; v.ExpiresUnix += 10; return v }())},
		{"extended", reservationResponse(func() SelectedReservationReceipt { v := q; v.ExpiresUnix++; return v }())},
		{"cancelled", reservationResponse(func() SelectedReservationReceipt { v := q; v.Cancelled = true; return v }())},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			n := 0
			a := selectionAgent(func(req *http.Request) (*http.Response, error) {
				n++
				verifyReservationRPC(t, req, r)
				if req.URL.Path == "/v1/reservation-capability" {
					return selectionResponse(200, reservationCapabilityResponse()), nil
				}
				if req.URL.Path != "/v1/reserve-selected" {
					t.Fatal("fallback")
				}
				return selectionResponse(200, tc.body), nil
			})
			if got, err := a.ReserveSelected(context.Background(), r); !errors.Is(err, ErrAgentSelectionMismatch) || got != (SelectedReservationReceipt{}) || n != 2 {
				t.Fatalf("malformed accepted %v %d", err, n)
			}
		})
	}
	for _, status := range []int{404, 405, 401, 403, 409, 503, 302} {
		n := 0
		a := selectionAgent(func(req *http.Request) (*http.Response, error) {
			n++
			if req.URL.Path != "/v1/reservation-capability" {
				t.Fatal("unnegotiated")
			}
			return selectionResponse(status, []byte("private server detail")), nil
		})
		if _, err := a.ReserveSelected(context.Background(), r); err == nil || strings.Contains(err.Error(), "private") || n != 1 {
			t.Fatal("bad capability handling", status, err)
		}
	}
	for _, tc := range []struct {
		name string
		q    SelectedReservationReceipt
	}{
		{"changed valid fingerprint", func() SelectedReservationReceipt { v := q; v.OldIdentitySHA256 = strings.Repeat("f", 64); return v }()},
		{"shifted valid time", func() SelectedReservationReceipt { v := q; v.CreatedUnix--; v.ExpiresUnix--; return v }()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := selectionAgent(func(req *http.Request) (*http.Response, error) {
				if req.URL.Path == "/v1/reservation-capability" {
					return selectionResponse(200, reservationCapabilityResponse()), nil
				}
				return selectionResponse(200, reservationResponse(tc.q)), nil
			})
			if _, err := a.RecheckSelectedReservation(context.Background(), q); !errors.Is(err, ErrAgentSelectionMismatch) {
				t.Fatal("changed receipt accepted")
			}
		})
	}
}
func TestReservationConcurrentPendingChangeFailsClosed(t *testing.T) {
	ctx := context.Background()
	f, c, r := reservationFixture(t)
	q := reservationReceipt(r)
	a := selectionAgent(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/v1/reservation-capability" {
			return selectionResponse(200, reservationCapabilityResponse()), nil
		}
		// Synthetic concurrent writer, not mutation by reservation helper.
		if _, err := f.store.CancelPending(ctx, f.row.TenantID, c); err != nil {
			t.Fatal(err)
		}
		return selectionResponse(200, reservationResponse(q)), nil
	})
	if got, err := f.store.CheckPendingReservation(ctx, a, f.row.TenantID, c, r.HostID, r.RequestKey, nil, false); !errors.Is(err, ErrSelectionConflict) || got != (SelectedReservationReceipt{}) {
		t.Fatal("stale response accepted", err)
	}
	if s := mustSnapshot(t, f); s.Pending != nil || s.InstallationGeneration != 4 || s.Revision != 2 {
		t.Fatal("unexpected mutation")
	}
}
func TestReservationLostReplyExactRetry(t *testing.T) {
	ctx := context.Background()
	f, c, r := reservationFixture(t)
	q := reservationReceipt(r)
	n := 0
	a := selectionAgent(func(req *http.Request) (*http.Response, error) {
		verifyReservationRPC(t, req, r)
		if req.URL.Path == "/v1/reservation-capability" {
			return selectionResponse(200, reservationCapabilityResponse()), nil
		}
		n++
		if n == 1 {
			return nil, io.ErrUnexpectedEOF
		}
		return selectionResponse(200, reservationResponse(q)), nil
	})
	if _, err := f.store.CheckPendingReservation(ctx, a, f.row.TenantID, c, r.HostID, r.RequestKey, nil, false); !errors.Is(err, ErrAgentOffline) {
		t.Fatal(err)
	}
	if got, err := f.store.CheckPendingReservation(ctx, a, f.row.TenantID, c, r.HostID, r.RequestKey, nil, false); err != nil || got != q || n != 2 {
		t.Fatal("exact retry", err)
	}
	// Check exact JSON independent of client marshal via fixed field count.
	raw := selectionJSON(q)
	var decoded map[string]json.RawMessage
	if json.Unmarshal(raw, &decoded) != nil || len(decoded) != 5 {
		t.Fatal("wrong receipt schema")
	}
}
