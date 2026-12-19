package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestCatalogValidation(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	m := manager{catalog: t.TempDir(), pub: pub}
	binary := []byte("fixture")
	put := func(name string, b []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(m.catalog, name), b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	release := Release{ding, runtime.GOOS, runtime.GOARCH, checksum(binary)}
	sign := func() {
		meta, _ := json.Marshal(release)
		put("release.json", meta)
		put("release.sig", ed25519.Sign(priv, meta))
	}
	sign()
	put("dingtalk", binary)
	if _, e := m.verified(); e != nil {
		t.Fatal(e)
	}
	put("dingtalk", []byte("substitute"))
	if _, e := m.verified(); e == nil {
		t.Fatal("accepted modified package")
	}
	put("dingtalk", binary)
	put("release.sig", []byte("bad"))
	if _, e := m.verified(); e == nil {
		t.Fatal("accepted modified signature")
	}
	release.Arch = "unknown"
	sign()
	if _, e := m.verified(); e == nil {
		t.Fatal("accepted wrong platform")
	}
	release.Arch = runtime.GOARCH
	release.ID = "another"
	sign()
	if _, e := m.verified(); e == nil {
		t.Fatal("accepted another ID")
	}
}
func TestRejectUserSelectedCommands(t *testing.T) {
	for _, body := range []string{`{"pluginId":"thingspanel.dingtalk","pluginVersion":"1.0.1","url":"http://example.com"}`, `{"pluginId":"thingspanel.dingtalk","pluginVersion":"0"}`, `{}{}`} {
		w := httptest.NewRecorder()
		(&manager{}).ServeHTTP(w, httptest.NewRequest("POST", "/install", strings.NewReader(body)))
		if w.Code != 400 {
			t.Fatalf("unexpected status %d", w.Code)
		}
	}
}
