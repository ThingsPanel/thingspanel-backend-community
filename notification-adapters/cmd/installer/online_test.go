package main

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

func TestRangeMirror(t *testing.T) {
	data := bytes.Repeat([]byte("notification"), 50123)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var a, b int
		if _, err := fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-%d", &a, &b); err != nil {
			http.Error(w, "missing range", 400)
			return
		}
		b = min(len(data)-1, b)
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", a, b, len(data)))
		w.WriteHeader(206)
		w.Write(data[a : b+1])
	}))
	defer server.Close()
	got, e := fetch(context.Background(), server.Client(), server.URL)
	if e != nil || !bytes.Equal(data, got) {
		t.Fatal("range assembly", e)
	}
}
func TestRejectExtraArchiveMembers(t *testing.T) {
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	z.Create("../executable")
	z.Close()
	if unpack(buf.Bytes(), t.TempDir()) == nil {
		t.Fatal("unexpected path accepted")
	}
}
func TestPublishedPackage(t *testing.T) {
	if os.Getenv("TP_VERIFY_PUBLISHED") != "1" {
		t.Skip("live mirror")
	}
	m := manager{pub: read("publisher.pub"), state: t.TempDir(), catalog: t.TempDir()}
	if _, e := m.packageBytes(); e != nil {
		t.Fatal(e)
	}
	if _, e := m.packageBytes(); e != nil {
		t.Fatal("restart cache:", e)
	}
}
