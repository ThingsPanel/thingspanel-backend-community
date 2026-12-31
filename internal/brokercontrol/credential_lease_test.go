package brokercontrol

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	bc "project/internal/brokercontract"
	"strings"
	"testing"
	"time"
)

type leaseProtocolRepository struct {
	*fakeRepository
	acks      int
	recordErr error
}

func (r *leaseProtocolRepository) RecordCredentialLease(context.Context, bc.AuthRequest, bc.Grant) error {
	return r.recordErr
}
func (r *leaseProtocolRepository) CredentialLeasesReady(context.Context) error { return nil }
func (r *leaseProtocolRepository) AcknowledgeCredentialLease(context.Context, bc.CredentialLeaseAck) error {
	r.acks++
	return nil
}

func TestCredentialLeaseConflictReturnsExplicitDenial(t *testing.T) {
	repo := &leaseProtocolRepository{fakeRepository: &fakeRepository{}, recordErr: ErrBindingConflict}
	owner := testOwner(t, repo, nil)
	req := bc.AuthRequest{BrokerCell: "community", BrokerInstance: "node-1", ConnectionNonce: "nonce", WireClientID: "client"}
	principal := bc.Principal{Kind: bc.PrincipalDevice, TenantID: "tenant-a", DeviceID: "device-a"}
	policy := bc.Policy{MaxPayload: 1024, MaxQoS: 1, RetainProfile: bc.RetainedLiveIngress}
	grant, err := owner.issueGrant(context.Background(), req, principal, policy, "", MappingVersion, nil, nil)
	if err != nil || grant.Allow || grant.DenyCode != "not_authorized" {
		t.Fatalf("credential conflict did not return an explicit denial: %+v, %v", grant, err)
	}
	repo.recordErr = errors.New("database unavailable")
	grant, err = owner.issueGrant(context.Background(), req, principal, policy, "", MappingVersion, nil, nil)
	if !errors.Is(err, ErrUnavailable) || grant.Allow {
		t.Fatalf("database failure was not reported as unavailable: %+v, %v", grant, err)
	}
}

func TestCredentialLeaseEndpointsRequireInstalledBrokerIdentity(t *testing.T) {
	repo := &leaseProtocolRepository{fakeRepository: &fakeRepository{}}
	owner, err := NewOwner(repo, Config{Tokens: []TokenBinding{{Token: testToken(), BrokerCell: "community", BrokerInstance: "node-1"}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/v1/credential-leases/ready", "/v1/credential-leases/ack"} {
		for _, valid := range []bool{false, true} {
			body := map[string]any{"broker_cell": "community", "broker_instance": "node-1"}
			if path == "/v1/credential-leases/ack" {
				body["connection_id"] = "connection-a"
				body["expires_at"] = time.Now().Add(time.Minute)
			}
			raw, _ := json.Marshal(body)
			req := httptest.NewRequest("POST", path, strings.NewReader(string(raw)))
			token := testToken()
			if !valid {
				token = strings.Repeat("z", 32)
			}
			req.Header.Set("Authorization", "Bearer "+token)
			res := httptest.NewRecorder()
			owner.Handler().ServeHTTP(res, req)
			if !valid && res.Code != 401 {
				t.Fatal("unauthenticated lease control accepted")
			}
			if valid && res.Code != 200 && res.Code != 204 {
				t.Fatalf("authorized endpoint failed: %d", res.Code)
			}
		}
	}
	if repo.acks != 1 {
		t.Fatal("unauthenticated ACK reached repository")
	}
}

func TestCredentialLeaseReadyChallengeRejectsLegacyOwner(t *testing.T) {
	repo := &leaseProtocolRepository{fakeRepository: &fakeRepository{}}
	owner, err := NewOwner(repo, Config{Tokens: []TokenBinding{{Token: testToken(), BrokerCell: "community", BrokerInstance: "node-1"}}})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/v1/credential-leases/ready", strings.NewReader(`{"broker_cell":"community","broker_instance":"node-1"}`))
	req.Header.Set("Authorization", "Bearer "+testToken())
	req.Header.Set("X-TP-Lease-Challenge", "123")
	res := httptest.NewRecorder()
	owner.Handler().ServeHTTP(res, req)
	if res.Code != 503 || res.Header().Get("X-TP-Device-Leases") != "" {
		t.Fatalf("legacy owner passed challenge: status=%d header=%q", res.Code, res.Header().Get("X-TP-Device-Leases"))
	}
}
