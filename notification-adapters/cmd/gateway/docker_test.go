package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encore.app/notification-adapters/catalog"
	"fmt"
	"io"
	"net/http"
	"os"
	"testing"
)

// Run only inside the dedicated disposable manager container; uses its Docker socket.
func TestDockerLifecycle(t *testing.T) {
	if os.Getenv("TP_GATEWAY_DOCKER_TEST") != "1" {
		t.Skip("explicit disposable Docker test required")
	}
	b, e := os.ReadFile("/fixture")
	if e != nil {
		t.Fatal(e)
	}
	raw := []byte(`{"plugin_id":"example.unknown","plugin_version":"1.0.0","capabilities":{"delivery_receipts":true}}`)
	sum := sha256.Sum256(raw)
	m := &manager{state: t.TempDir()}
	entry := catalog.Entry{PluginID: "example.unknown", PluginVersion: "1.0.0", ManifestSHA256: hex.EncodeToString(sum[:])}
	v, e := m.launch(entry, b, "test-token")
	if e != nil {
		t.Fatal(e)
	}
	defer m.remove(v)
	other := &manager{state: t.TempDir()}
	other.remove(v)
	if _, err := docker("inspect", v.Container); err != nil {
		t.Fatal("another installation removed owned container", err)
	}
	for _, kind := range []string{"container", "volume", "network"} {
		name := v.Container
		if kind == "network" {
			name = v.Network
		}
		if !m.owned(kind, name) {
			t.Fatalf("%s ownership label absent", kind)
		}
	}
	if !v.Receipts {
		t.Fatal("receipt capability absent")
	}
	resp, e := http.Get(v.Target + "/healthz")
	if e != nil {
		t.Fatal(e)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatal(resp.Status)
	}
	details, e := docker("inspect", "--format", "{{.HostConfig.ReadonlyRootfs}} {{.Config.User}} {{.HostConfig.Privileged}}", v.Container)
	if e != nil || details != "true 65532:65532 false" {
		t.Fatal(details, e)
	}
	_, e = docker("restart", v.Container)
	if e != nil {
		t.Fatal(e)
	}
	bad := entry
	bad.ManifestSHA256 = fmt.Sprintf("%064d", 0)
	if candidate, err := m.launch(bad, b, "bad-token"); err == nil {
		m.remove(candidate)
		t.Fatal("tampered manifest accepted")
	}
}
