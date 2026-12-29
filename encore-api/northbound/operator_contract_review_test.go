package northbound

// Review-only tests against the released source. The target below is a
// deliberately generic HTTP contract fixture, not the private connector.
// It runs in Encore's actual isolated PostgreSQL test database.
import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"encore.app/l1-access/authn"
	"encore.dev/beta/auth"
	"encore.dev/beta/errs"
	"encore.dev/et"
	"github.com/google/uuid"
)

type operatorFixture struct {
	mu                 sync.Mutex
	expectedConnection string
	opens              int
	writes             []WriteItem
}

const operatorReviewToken = "review-fixture-only-plugin"
const operatorReviewID = "io.thingspanel.review.loopback"

func (f *operatorFixture) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer "+operatorReviewToken {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	switch r.URL.Path {
	case pathDescribe:
		_ = json.NewEncoder(w).Encode(Descriptor{ContractVersion: ContractVersion, ID: operatorReviewID, Version: "0.0.1", DisplayName: "Isolated generic fixture", Capabilities: Capabilities{EventTypes: []string{"telemetry"}, Batch: true, AckLevel: AckDestinationAcked, Idempotency: "conditional", MaxBatchEvents: 20}, ConfigSchema: json.RawMessage("{}")})
	case pathOpen:
		var req OpenRequest
		if json.NewDecoder(r.Body).Decode(&req) != nil || req.ConnectionID != f.expectedConnection || req.ContractVersion != ContractVersion {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		f.opens++
		_ = json.NewEncoder(w).Encode(OpenResponse{OK: true, InstanceID: "synthetic-instance"})
	case pathWrite:
		var req WriteRequest
		if json.NewDecoder(r.Body).Decode(&req) != nil || req.ConnectionID != f.expectedConnection || req.InstanceID != "synthetic-instance" || req.ContractVersion != ContractVersion {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		res := WriteResponse{ContractVersion: ContractVersion}
		for _, item := range req.Items {
			f.writes = append(f.writes, item)
			res.Results = append(res.Results, WriteResult{DeliveryID: item.DeliveryID, Status: OutcomeDelivered, AckLevel: AckDestinationAcked})
		}
		_ = json.NewEncoder(w).Encode(res)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}
func (f *operatorFixture) seen() (int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.opens, len(f.writes)
}
func operatorPrincipal(t *testing.T, tenant, role string) {
	t.Helper()
	user := uuid.NewString()
	et.OverrideAuthInfo(auth.UID(user), &authn.Data{UserID: user, TenantID: tenant, Roles: []string{role}})
	if d := authn.CurrentData(); d == nil || d.TenantID != tenant {
		t.Fatal("explicit test principal missing")
	}
}
func TestOperatorRegistrationAndDeliveryOnReleasedNorthbound(t *testing.T) {
	ctx := context.Background()
	tenantA, tenantB, device := uuid.NewString(), uuid.NewString(), uuid.NewString()
	fixture := &operatorFixture{}
	// The official package reads environment once. The runner supplies the
	// exact fixed loopback fixture registration before the app starts.
	// Never mutate process-wide config while real workers may be running.
	listener, err := net.Listen("tcp", "127.0.0.1:58220")
	if err != nil {
		t.Fatal(err)
	}
	endpoint := httptest.NewUnstartedServer(fixture)
	_ = endpoint.Listener.Close()
	endpoint.Listener = listener
	endpoint.Start()
	defer endpoint.Close()
	defer et.OverrideAuthInfo("", nil)
	if cfg.ServiceToken != "review-fixture-only-source" || len(cfg.Connectors) != 1 || cfg.Connectors[0].ID != operatorReviewID || cfg.Connectors[0].Endpoint != "http://127.0.0.1:58220" || cfg.Connectors[0].Token != operatorReviewToken {
		t.Fatal("expected exact isolated configuration from runner")
	}
	if err := bootstrapInstallations(ctx, cfg.Connectors); err != nil {
		t.Fatal(err)
	}
	probeInstallations(ctx)
	operatorPrincipal(t, tenantA, "TENANT_ADMIN")
	cat, err := ListConnectors(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, v := range cat.Connectors {
		if v.ID == operatorReviewID && v.State == "ready" && v.Version == "0.0.1" {
			found = true
		}
	}
	if !found {
		t.Fatal("operator registered fixture not ready")
	}
	inp := &ConnectionInput{Name: "review A", ConnectorID: operatorReviewID, Config: json.RawMessage("{}")}
	conn, err := CreateConnection(ctx, inp)
	if err != nil {
		t.Fatal(err)
	}
	fixture.mu.Lock()
	fixture.expectedConnection = conn.ID
	fixture.mu.Unlock()
	if _, err := CreateConnection(ctx, &ConnectionInput{Name: "unregistered", ConnectorID: "https://example.invalid", Config: json.RawMessage("{}")}); err == nil {
		t.Fatal("tenant supplied unregistered destination")
	}
	operatorPrincipal(t, tenantB, "TENANT_ADMIN")
	if _, err := GetConnection(ctx, conn.ID); errs.Code(err) != errs.Unavailable {
		t.Fatalf("released tenant B read denial: %v", err)
	}
	if _, err := GetConnection(ctx, uuid.NewString()); errs.Code(err) != errs.Unavailable {
		t.Fatalf("released missing connection must be indistinguishable from foreign: %v", err)
	}
	if _, err := UpdateConnection(ctx, conn.ID, &ConnectionInput{Name: "forged", ExpectedRevision: 1, Config: json.RawMessage("{}")}); errs.Code(err) != errs.NotFound {
		t.Fatalf("tenant B update A connection: %v", err)
	}
	operatorPrincipal(t, tenantA, "TENANT_VIEWER")
	if _, err := CreateConnection(ctx, inp); errs.Code(err) != errs.PermissionDenied {
		t.Fatalf("viewer manage result %v", err)
	}
	operatorPrincipal(t, tenantA, "TENANT_ADMIN")
	p, err := CreatePipeline(ctx, &PipelineInput{Name: "review", ConnectionID: conn.ID, Filter: json.RawMessage(`{"deviceIds":["` + device + `"],"eventTypes":["telemetry"]}`), Transform: json.RawMessage(`{"include":["measurement"]}`)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ActivatePipeline(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	operatorPrincipal(t, tenantB, "TENANT_ADMIN")
	if _, err := GetPipeline(ctx, p.ID); errs.Code(err) != errs.Unavailable {
		t.Fatalf("released tenant B read pipeline denial: %v", err)
	}
	if _, err := GetPipeline(ctx, uuid.NewString()); errs.Code(err) != errs.Unavailable {
		t.Fatalf("released missing pipeline must be indistinguishable from foreign: %v", err)
	}
	operatorPrincipal(t, tenantA, "TENANT_ADMIN")
	// Authenticated relay fixture uses the official internal ingress API;
	// no device or source outbox is fabricated as having accepted real data.
	evt := func(tenant, id string, v int) SourceEnvelope {
		now := time.Now().UTC()
		raw, _ := json.Marshal(map[string]int{"measurement": v})
		return SourceEnvelope{ContractVersion: SourceContractVersion, EventID: id, TenantID: tenant, DeviceID: device, EventType: "telemetry", OccurredAt: now, ReceivedAt: now, Source: "isolated-review", Subject: "devices/" + device, Data: raw}
	}
	a1 := evt(tenantA, uuid.NewString(), 12)
	b1 := evt(tenantB, uuid.NewString(), 99)
	if _, err := IngestEvents(ctx, &InboxRequest{ServiceToken: "wrong", ContractVersion: SourceContractVersion, Events: []SourceEnvelope{a1}}); errs.Code(err) != errs.Unauthenticated {
		t.Fatalf("untrusted relay result %v", err)
	}
	res, err := IngestEvents(ctx, &InboxRequest{ServiceToken: cfg.ServiceToken, ContractVersion: SourceContractVersion, SourceProfile: "ingress_v1", Events: []SourceEnvelope{a1, b1}})
	if err != nil || res.Accepted != 2 || res.Fanout != 1 {
		t.Fatalf("inbox fanout %v %v", res, err)
	}
	res, err = IngestEvents(ctx, &InboxRequest{ServiceToken: cfg.ServiceToken, ContractVersion: SourceContractVersion, Events: []SourceEnvelope{a1}})
	if err != nil || res.Duplicate != 1 || res.Fanout != 0 {
		t.Fatalf("duplicate inbox %v %v", res, err)
	}
	// Use real claim/delivery functions. A background worker may win the lease;
	// wait for ledger confirmation rather than assuming the caller wins.
	waitDelivery := func(eventID string) {
		t.Helper()
		cutoff := time.Now().Add(12 * time.Second)
		for time.Now().Before(cutoff) {
			claimed, err := claimBatch(ctx, 20)
			if err != nil {
				t.Fatal(err)
			}
			for _, it := range claimed {
				if it.TenantID != tenantA {
					t.Fatal("unexpected foreign delivery")
				}
				deliverBatch(ctx, it.ConnectionID, []claimedDelivery{it})
			}
			rows, err := ListDeliveries(ctx, &DeliveryListRequest{PipelineID: p.ID})
			if err != nil {
				t.Fatal(err)
			}
			for _, v := range rows.Deliveries {
				if v.EventID == eventID && v.State == StateDelivered && v.AckLevel == AckDestinationAcked {
					return
				}
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatal("actual ledger did not confirm delivery")
	}
	waitDelivery(a1.EventID)
	a2 := evt(tenantA, uuid.NewString(), 23)
	res, err = IngestEvents(ctx, &InboxRequest{ServiceToken: cfg.ServiceToken, ContractVersion: SourceContractVersion, Events: []SourceEnvelope{a2}})
	if err != nil || res.Fanout != 1 {
		t.Fatalf("second batch %v %v", res, err)
	}
	waitDelivery(a2.EventID)
	if n, w := fixture.seen(); n < 2 || w != 2 {
		t.Fatalf("unexpected wire calls: open=%d write=%d", n, w)
	}
	operatorPrincipal(t, tenantB, "TENANT_ADMIN")
	foreign, err := ListDeliveries(ctx, &DeliveryListRequest{PipelineID: p.ID})
	if err != nil || len(foreign.Deliveries) != 0 {
		t.Fatalf("foreign ledger: %v %v", foreign, err)
	}
	operatorPrincipal(t, tenantA, "TENANT_ADMIN")
	if _, err := DisablePipeline(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	res, err = IngestEvents(ctx, &InboxRequest{ServiceToken: cfg.ServiceToken, ContractVersion: SourceContractVersion, Events: []SourceEnvelope{evt(tenantA, uuid.NewString(), 42)}})
	if err != nil || res.Fanout != 0 {
		t.Fatalf("disabled fanout %v %v", res, err)
	}
	if _, err := DeleteConnection(ctx, conn.ID); errs.Code(err) != errs.Aborted {
		t.Fatal("active-history connection deleted")
	}
	t.Log("PASS actual northbound operator registration, explicit role isolation, authenticated inbox, two delivery batches and retained ledger")
}
