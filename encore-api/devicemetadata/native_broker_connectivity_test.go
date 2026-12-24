package devicemetadata

import (
	"context"
	"encoding/json"
	"encore.app/internal/communityclient"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestBrokerEvidenceRead(t *testing.T) {
	t.Setenv("TP_MQTT_INPUT_PROFILE", "legacy")
	if _, err := nativeBrokerConnectivity(context.Background(), nativeDeviceReadIdentity{}, "d"); err != errConnectivityUnsupported {
		t.Fatal(err)
	}
	token := strings.Repeat("a", 32)
	t.Setenv("TP_BROKER_EVIDENCE_TOKEN", token)
	for _, tc := range []struct {
		tenant, status string
		fresh          bool
		age            time.Duration
		want           string
	}{
		{"short", "online", true, 0, "online"},
		{"short", "offline", true, 0, "offline"},
		{"short", "online", false, 0, "unknown"},
		{"other", "online", true, 0, ""},
		{"short", "online", true, time.Minute, ""},
		{"short", "broken", true, 0, ""},
	} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer "+token || r.URL.Path != "/v1/runtime/evidence" || r.Method != "POST" {
				w.WriteHeader(401)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"tenant": tc.tenant, "device": "d", "status": tc.status, "fresh": tc.fresh, "asOf": time.Now().Add(-tc.age)})
		}))
		t.Setenv("TP_BROKER_OWNER_URL", s.URL)
		got, err := requestBrokerEvidence(context.Background(), "short", "d")
		s.Close()
		if got != tc.want || (err != nil) != (tc.want == "") {
			t.Fatal(tc, got, err)
		}
	}
}

func TestBrokerEvidenceBatch(t *testing.T) {
	t.Setenv("TP_MQTT_INPUT_PROFILE", "ingress_v1")
	token := strings.Repeat("a", 32)
	t.Setenv("TP_BROKER_EVIDENCE_TOKEN", token)
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set("Authorization", "Bearer user")
	ctx := nativeRuntimeReadContext(r)
	reader := brokerSummaryReader{tenant: "short"}
	for _, tc := range []struct {
		tenant string
		age    time.Duration
		ok     bool
	}{{"short", 0, true}, {"other", 0, false}, {"short", time.Minute, false}} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var q struct {
				Tenant    string
				DeviceIds []string
			}
			if r.URL.Path != "/v1/runtime/evidence/batch" || r.Header.Get("Authorization") != "Bearer "+token || json.NewDecoder(r.Body).Decode(&q) != nil || q.Tenant != "short" || len(q.DeviceIds) != 1 || q.DeviceIds[0] != "a" {
				t.Error("bad request")
				w.WriteHeader(400)
				return
			}
			at := time.Now().Add(-tc.age)
			json.NewEncoder(w).Encode(map[string]any{"tenant": tc.tenant, "items": []communityclient.RuntimeSummary{{DeviceID: "a", Connectivity: "online", ObservedAt: &at, Available: true}}})
		}))
		t.Setenv("TP_BROKER_OWNER_URL", server.URL)
		if _, err := reader.GetRuntimeSummaries(context.Background(), []string{"a"}); err == nil {
			t.Error("missing user")
		}
		_, err := reader.GetRuntimeSummaries(ctx, []string{"a"})
		server.Close()
		if (err == nil) != tc.ok {
			t.Fatalf("%+v: %v", tc, err)
		}
	}
}

func TestBrokerTopicScope(t *testing.T) {
	token := strings.Repeat("x", 32)
	t.Setenv("TP_MQTT_INPUT_PROFILE", "ingress_v1")
	t.Setenv("TP_BROKER_EVIDENCE_TOKEN", token)
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set("Authorization", "Bearer user")
	identity := nativeDeviceReadIdentity{rawTenant: "short", tenantID: normalizePrincipalID("short")}
	for _, tc := range []struct {
		tenant, device, version string
		ok                      bool
	}{{"short", "d", "standard-v1", true}, {"other", "d", "standard-v1", false}, {"short", "wrong", "standard-v1", false}, {"short", "d", "unsupported", false}} {
		h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v1/runtime/connection-topics" || r.Header.Get("Authorization") != "Bearer "+token {
				t.Error("wrong topics request")
			}
			json.NewEncoder(w).Encode(map[string]any{"tenant": tc.tenant, "device": tc.device, "topics": map[string]any{"available": true, "mappingVersion": tc.version, "items": []map[string]string{{"topic": "fixture", "purpose": "telemetry", "direction": "publish"}}}})
		}))
		t.Setenv("TP_BROKER_OWNER_URL", h.URL)
		_, err := readBrokerTopics(nativeRuntimeReadContext(r), identity, "d")
		h.Close()
		if (err == nil) != tc.ok {
			t.Fatal(tc, err)
		}
	}
}
