package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"project/internal/brokercontrol"
	"project/internal/brokerstate"
	"strings"
	"testing"
	"time"
)

func TestOwnerEvidence(t *testing.T) {
	token := strings.Repeat("x", 32)
	calls := 0
	h := withEvidence(http.NotFoundHandler(), token, func(ctx context.Context, tenant, device string) (brokerstate.Evidence, error) {
		calls++
		if tenant != "short" || device != "device-a" {
			return brokerstate.Evidence{}, brokerstate.ErrDeviceUnavailable
		}
		return brokerstate.Evidence{DeviceID: device, Status: "online", Fresh: true, AsOf: time.Now(), BrokerCell: "private"}, nil
	}, nil, nil)
	for _, tc := range []struct {
		token, tenant string
		status        int
	}{{"wrong", "short", 401}, {token, "", 400}, {token, "other", 404}, {token, "short", 200}} {
		r := httptest.NewRequest("POST", "/v1/runtime/evidence", strings.NewReader(`{"tenant":"`+tc.tenant+`","device":"device-a"}`))
		r.Header.Set("Authorization", "Bearer "+tc.token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.status || strings.Contains(w.Body.String(), "private") {
			t.Fatal(w.Code)
		}
	}
	if calls != 2 {
		t.Fatal(calls)
	}
}

func TestEvidenceRequiresDedicatedCredential(t *testing.T) {
	token := strings.Repeat("a", 32)
	if !dedicatedEvidenceToken(token, nil, nil) || dedicatedEvidenceToken(token, []brokercontrol.TokenBinding{{Token: token}}, nil) || dedicatedEvidenceToken(token, nil, []brokercontrol.ServiceCredential{{Password: token}}) {
		t.Fatal("control and evidence credentials must be separate")
	}
}

func TestOwnerEvidenceBatch(t *testing.T) {
	token := strings.Repeat("t", 32)
	h := withEvidence(http.NotFoundHandler(), token, nil, func(_ context.Context, tenant string, ids []string) ([]brokerstate.Summary, error) {
		if tenant != "a" {
			return nil, brokerstate.ErrDeviceUnavailable
		}
		if len(ids) != 2 {
			t.Fatal(ids)
		}
		return []brokerstate.Summary{{DeviceID: ids[0]}, {DeviceID: ids[1]}}, nil
	}, nil)
	for _, tc := range []struct {
		auth, body string
		code       int
	}{
		{"", `{"tenant":"a","deviceIds":["a","b"]}`, 401},
		{token, `{"tenant":"a","deviceIds":["a","a"]}`, 400},
		{token, `{"tenant":"b","deviceIds":["a","b"]}`, 404},
		{token, `{"tenant":"a","deviceIds":["a","b"]}`, 200},
	} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/v1/runtime/evidence/batch", strings.NewReader(tc.body))
		r.Header.Set("Authorization", "Bearer "+tc.auth)
		h.ServeHTTP(w, r)
		if w.Code != tc.code {
			t.Fatalf("%d want %d", w.Code, tc.code)
		}
	}
}

func TestOwnerConnectionTopics(t *testing.T) {
	token := strings.Repeat("x", 32)
	calls := 0
	h := withEvidence(http.NotFoundHandler(), token, nil, nil, func(ctx context.Context, tenant, id string) (brokercontrol.ConnectionTopics, error) {
		calls++
		if tenant != "a" || id != "d" {
			t.Fatal("wrong scope")
		}
		return brokercontrol.ConnectionTopics{Available: true, Items: []brokercontrol.ConnectionTopic{{Topic: "one"}}}, nil
	})
	for _, auth := range []string{"", token} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/v1/runtime/connection-topics", strings.NewReader(`{"tenant":"a","device":"d"}`))
		req.Header.Set("Authorization", "Bearer "+auth)
		h.ServeHTTP(w, req)
		if auth == "" && w.Code != 401 || auth != "" && (w.Code != 200 || !strings.Contains(w.Body.String(), "one")) {
			t.Fatal(w.Code)
		}
	}
	if calls != 1 {
		t.Fatal(calls)
	}
}
