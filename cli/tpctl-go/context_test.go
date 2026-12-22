package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestContextIsolation(t *testing.T) {
	t.Setenv("TPCTL_CONFIG_DIR", t.TempDir())
	for _, k := range []string{"TPCTL_TOKEN", "TP_AUTH_TOKEN", "TPCTL_TENANT", "TPCTL_BASE_URL"} {
		t.Setenv(k, "")
	}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/user/detail":
			if r.Header.Get("x-token") != "hidden-key" {
				w.WriteHeader(401)
				return
			}
			io.WriteString(w, `{"code":200,"data":{"id":"abc","password":"hidden-key"}}`)
		case "/api/v2/devices":
			if r.Header.Get("Authorization") != "Bearer hidden-key" || r.URL.Query().Get("pageSize") != "1" {
				t.Error("wrong native request")
			}
			io.WriteString(w, `{"data":{"items":[]},"meta":{}}`)
		default:
			t.Error("unexpected path")
			w.WriteHeader(404)
		}
	}))
	defer s.Close()
	stdin, writer, _ := os.Pipe()
	defer stdin.Close()
	io.WriteString(writer, "hidden-key\n")
	writer.Close()
	old := os.Stdin
	os.Stdin = stdin
	defer func() { os.Stdin = old }()
	check := func(want int, args ...string) {
		var buf bytes.Buffer
		g := defaultGlobal()
		got, ok := runContext(args, &g, &buf, &buf)
		if !ok || got != want || strings.Contains(buf.String(), "hidden-key") {
			t.Fatalf("%s unexpected code or secret exposure, got %d", args[0], got)
		}
	}
	check(exitUsage, "login", "http://example.org", "--token-stdin")
	check(0, "login", s.URL, "--name", "local", "--token-stdin")
	check(0, "context", "list")
	check(0, "context", "use", "local")
	check(0, "doctor")
	check(0, "whoami")
	for _, external := range []bool{true, false} {
		g := defaultGlobal()
		g.explicitBase = external
		_, ok := runContext([]string{"device", "list"}, &g, io.Discard, io.Discard)
		if ok || external && (g.token != "" || g.gateway) || !external && (g.token != "hidden-key" || g.baseURL != s.URL || !g.gateway) {
			t.Fatal("unexpected context resolution")
		}
	}
	check(0, "logout")
	check(exitDenied, "whoami")
}

// Tests must never use the developer's selected environment or real token.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "tpctl-test-*")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)
	if err := os.Setenv("TPCTL_CONFIG_DIR", dir); err != nil {
		panic(err)
	}
	for _, k := range []string{"TPCTL_TOKEN", "TP_AUTH_TOKEN", "TPCTL_TENANT", "TPCTL_BASE_URL"} {
		os.Unsetenv(k)
	}
	os.Unsetenv("TPCTL_READ_ONLY")
	m.Run()
}
