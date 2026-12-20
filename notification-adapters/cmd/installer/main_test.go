package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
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
	release := Release{selectedRelease, runtime.GOOS, runtime.GOARCH, checksum(binary)}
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

func TestUninstallRelease(t *testing.T) {
	m := manager{state: t.TempDir()}
	if err := m.ensureToken(); err != nil {
		t.Fatal(err)
	}
	first := m.token
	child := exec.Command("sleep", "30")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	m.cmd = child
	defer m.stop()
	marker := filepath.Join(m.state, "installed")
	cache := filepath.Join(m.state, "signed-"+selectedRelease.Version)
	if err := os.WriteFile(marker, []byte("test"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(cache, 0700); err != nil {
		t.Fatal(err)
	}
	post := func(s Selection) int {
		b, _ := json.Marshal(s)
		w := httptest.NewRecorder()
		m.ServeHTTP(w, httptest.NewRequest("POST", "/uninstall", strings.NewReader(string(b))))
		return w.Code
	}
	if post(Selection{"thingspanel.smtp", "1.0.1"}) != 400 {
		t.Fatal("accepted builtin")
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatal(err)
	}
	if post(selectedRelease) != 204 || post(selectedRelease) != 204 {
		t.Fatal("uninstall is not retry safe")
	}
	for _, p := range []string{marker, cache, filepath.Join(m.state, "service-token")} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatal("left uninstall state", p)
		}
	}
	if m.cmd != nil || child.ProcessState == nil {
		t.Fatal("plugin still running")
	}
	restarted := manager{state: m.state}
	if err := restarted.restore(); err != nil || restarted.cmd != nil || restarted.token != "" {
		t.Fatal("restart revived uninstalled plugin", err)
	}
	if err := m.ensureToken(); err != nil || first == m.token {
		t.Fatal("credential not rotated")
	}
}

func TestRejectOtherPluginOnSameVersion(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	m := manager{catalog: t.TempDir(), pub: pub}
	binary := []byte("fixture")
	meta, err := json.Marshal(Release{Selection{"thingspanel.aliyunsms", "1.0.1"}, runtime.GOOS, runtime.GOARCH, checksum(binary)})
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{"release.json": meta, "release.sig": ed25519.Sign(priv, meta), "dingtalk": binary} {
		if err := os.WriteFile(filepath.Join(m.catalog, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := m.verified(); err == nil {
		t.Fatal("accepted SMS package in DingTalk installer")
	}
}
