package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPublishedEvidenceIdentity(t *testing.T) {
	key := strings.Repeat("p", 32)
	h := withPublishedEvidence(http.NotFoundHandler(), key, nil)
	for _, v := range []struct {
		method, secret string
		code           int
	}{{"GET", key, 405}, {"POST", "", 401}, {"POST", strings.Repeat("r", 32), 401}, {"POST", key, 400}} {
		req := httptest.NewRequest(v.method, "/v1/runtime/published-evidence", strings.NewReader("{}"))
		req.Header.Set("Authorization", "Bearer "+v.secret)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != v.code {
			t.Errorf("got %d want %d", w.Code, v.code)
		}
	}
}
