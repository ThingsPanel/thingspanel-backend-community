package catalog

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestVerifiedLifecycle(t *testing.T) {
	ctx := context.Background()
	root, secret, _ := ed25519.GenerateKey(rand.Reader)
	pin, publisher, _ := ed25519.GenerateKey(rand.Reader)
	dir, submission, cache := t.TempDir(), t.TempDir(), t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	write := func(path string, data []byte) { must(os.WriteFile(path, data, 0600)) }
	read := func(path string) []byte { v, err := os.ReadFile(path); must(err); return v }
	pub := filepath.Join(cache, "root.pub")
	write(pub, root)
	exe := filepath.Join(cache, "fixture")
	data := make([]byte, 64)
	if Platform() == "darwin-arm64" {
		copy(data, []byte{0xcf, 0xfa, 0xed, 0xfe, 12, 0, 0, 1})
		data[12] = 2
	} else {
		copy(data, []byte{127, 'E', 'L', 'F', 2, 1})
		data[16] = 2
		data[18] = 62
		if Platform() == "linux-arm64" {
			data[18] = 183
		}
	}
	if matchesPlatform(data, "invalid") || matchesPlatform([]byte("invalid binary"), Platform()) {
		t.Fatal("invalid platform accepted")
	}
	write(exe, data)
	entry := Entry{PluginID: "fixture.robot", PluginVersion: "1.0.0", Name: "Robot", Channel: "im", ManifestSHA256: Digest(data)}
	must(Pack(submission, entry, map[string]string{Platform(): exe}, publisher))
	publish := func(k []byte) error { return Update(dir, submission, key(entry), k, secret, false, time.Hour) }
	if publish(root) == nil {
		t.Fatal("unapproved publisher")
	}
	must(publish(pin))
	if publish(pin) == nil {
		t.Fatal("overwrote release")
	}
	st, err := New(dir, pub, cache)
	must(err)
	path := filepath.Join(dir, Filename)
	first := read(path)
	var header Signed
	must(json.Unmarshal(first, &header))
	header.Signature[0] ^= 1
	bad, _ := json.Marshal(header)
	write(path, bad)
	if _, err = st.List(ctx); err == nil {
		t.Fatal("tampered catalog")
	}
	write(path, first)
	files, _ := filepath.Glob(filepath.Join(dir, "*.zip"))
	good := read(files[0])
	write(files[0], []byte("invalid"))
	fetch := func() error {
		_, b, err := st.Fetch(ctx, entry.PluginID, entry.PluginVersion)
		if err == nil && !bytes.Equal(data, b) {
			t.Fatal("wrong package")
		}
		return err
	}
	if fetch() == nil {
		t.Fatal("tampered package")
	}
	write(files[0], good)
	must(fetch())
	must(os.Remove(path))
	must(fetch())
	write(path, first)
	must(Update(dir, "", key(entry), nil, secret, false, time.Hour))
	if fetch() == nil {
		t.Fatal("withdrawn")
	}
	st, err = New(dir, pub, cache)
	must(err)
	restore := func() error { _, _, e := st.Restore(entry.PluginID, entry.PluginVersion); return e }
	must(restore())
	second := read(path)
	write(path, first)
	if _, err = st.List(ctx); err == nil {
		t.Fatal("rollback")
	}
	write(path, second)
	must(Update(dir, "", key(entry), nil, secret, true, time.Hour))
	_, err = st.List(ctx)
	must(err)
	if restore() == nil {
		t.Fatal("revoked")
	}
	index, err := parse(read(path), root)
	must(err)
	put := func() { s, e := sign(index, secret); must(e); b, _ := json.Marshal(s); write(path, b) }
	index.Revision++
	index.IssuedAt = time.Now().Unix() - 60
	index.ExpiresAt = time.Now().Unix() - 1
	put()
	if _, err = st.List(ctx); err == nil {
		t.Fatal("expired catalog")
	}
	index.ExpiresAt += 3600
	index.Releases[0].Release.Signature[0] ^= 1
	put()
	if _, err = st.List(ctx); err == nil {
		t.Fatal("invalid publisher signature")
	}
}
