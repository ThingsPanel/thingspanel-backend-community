package main

import (
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func TestGatewayTokenIsolationAndReceipts(t *testing.T) {
	a := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("a")) }))
	defer a.Close()
	b := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("b")) }))
	defer b.Close()
	path := filepath.Join(t.TempDir(), "routes.json")
	if e := saveRoutes(path, registry{"a": {Token: "one", Target: a.URL}, "b": {Token: "two", Target: b.URL}}); e != nil {
		t.Fatal(e)
	}
	for _, tt := range []struct {
		token, path string
		status      int
		body        string
	}{{"one", "/v1/manifest", 200, "a"}, {"two", "/v1/manifest", 200, "b"}, {"unknown", "/v1/manifest", 401, ""}, {"one", "/v1/query-receipt", 404, ""}} {
		method := "GET"
		if tt.path == "/v1/query-receipt" {
			method = "POST"
		}
		r := httptest.NewRequest(method, tt.path, nil)
		r.Header.Set("Authorization", "Bearer "+tt.token)
		w := httptest.NewRecorder()
		gateway(path).ServeHTTP(w, r)
		if w.Code != tt.status {
			t.Fatalf("%s: %d", tt.path, w.Code)
		}
		if tt.body != "" && w.Body.String() != tt.body {
			t.Fatal(w.Body.String())
		}
	}
}
func TestEgressRejectsLocalAddresses(t *testing.T) {
	for _, s := range []string{"127.0.0.1", "10.1.1.1", "172.18.0.2", "192.168.1.1", "169.254.169.254", "100.64.0.1", "::1", "fc00::1"} {
		if publicIP(net.ParseIP(s)) {
			t.Fatal(s)
		}
	}
	if !publicIP(net.ParseIP("8.8.8.8")) {
		t.Fatal("public denied")
	}
}

func TestProgressSurvivesRestartWithoutRouteLock(t *testing.T) {
	m := &manager{state: t.TempDir()}
	m.mark(progress{ID: "fixture.robot", Version: "1.0.0"}, "starting")
	next := &manager{state: m.state}
	next.interruptProgress()
	next.mu.Lock()
	defer next.mu.Unlock()
	w := httptest.NewRecorder()
	next.ServeHTTP(w, httptest.NewRequest("GET", "/progress", nil))
	if w.Code != 200 || next.progress().Stage != "interrupted" || next.progress().ID != "fixture.robot" {
		t.Fatal(w.Body.String())
	}
}
