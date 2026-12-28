package community

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"project/internal/api"
	"project/internal/api/sseapi"
	"project/pkg/endpoint"
	"project/pkg/global"
	"project/pkg/utils"
)

// Use a bound business operation without starting the application's workers.
func bindOne(t *testing.T, s *endpoint.Scope) http.HandlerFunc {
	t.Helper()
	_, signature := Plan(s.Operations())
	handlers, err := Bind(s.Operations(), signature)
	if err != nil || len(handlers) != 1 {
		t.Fatalf("bind: %v, %d handlers", err, len(handlers))
	}
	return handlers[0]
}

func TestBoundSSEFlushAndDisconnect(t *testing.T) {
	prev := global.TPSSEManager
	global.TPSSEManager = global.NewSSEManager()
	t.Cleanup(func() { global.TPSSEManager = prev })
	s := endpoint.NewScope()
	done := make(chan struct{})
	s.GET("/api/v1/events", func(c *endpoint.Call) {
		defer close(done)
		c.Set("claims", &utils.UserClaims{ID: "fixture", TenantID: "tenant"})
		c.Next()
	}, (&sseapi.SSEApi{}).HandleSystemEvents)
	server := httptest.NewServer(bindOne(t, s))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", server.URL+"/api/v1/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.Header.Get("Content-Type") != "text/event-stream" || res.Header.Get("X-Accel-Buffering") != "no" {
		t.Fatal("stream headers lost")
	}
	r := bufio.NewReader(res.Body)
	for _, want := range []string{"event: message\n", "data: Connected to system events\n", "\n"} {
		if line, err := r.ReadString('\n'); err != nil || line != want {
			t.Fatalf("SSE line %q: %v", line, err)
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("SSE did not exit after disconnect")
	}
}

func TestBoundMultipartUpload(t *testing.T) {
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Chdir(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := os.Chdir(cwd); err != nil {
			t.Error(err)
		}
	}()
	s := endpoint.NewScope()
	s.POST("/api/v1/file/up", (&api.UpLoadApi{}).UpFile, func(c *endpoint.Call) {
		if len(c.Errors) > 0 {
			t.Fatal(c.Errors)
		}
		c.Header("Stored", c.MustGet("data").(map[string]any)["path"].(string))
	})
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if err := form.WriteField("type", "image"); err != nil {
		t.Fatal(err)
	}
	part, err := form.CreateFormFile("file", "photo.png")
	if err != nil {
		t.Fatal(err)
	}
	const content = "\x89PNG\r\n\x1a\n\x00binary"
	if _, err = io.WriteString(part, content); err != nil {
		t.Fatal(err)
	}
	if err = form.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/api/v1/file/up", &body)
	req.Header.Set("Content-Type", form.FormDataContentType())
	out := httptest.NewRecorder()
	bindOne(t, s)(out, req)
	got, err := os.ReadFile(out.Header().Get("Stored"))
	if err != nil || string(got) != content {
		t.Fatalf("upload bytes changed: %v", err)
	}
}

func TestBoundCrossingPaths(t *testing.T) {
	scope := endpoint.NewScope()
	scope.GET("/bundles/:key/precheck", func(c *endpoint.Call) { c.Header("Selected", "check "+c.Param("key")) })
	scope.GET("/bundles/install/:id", func(c *endpoint.Call) { c.Header("Selected", "install "+c.Param("id")) })
	h := bindOne(t, scope)
	for _, tc := range []struct {
		method, path, want string
		code               int
	}{
		{"GET", "/bundles/install/precheck", "install precheck", 200},
		{"GET", "/bundles/other/precheck", "check other", 200},
		{"GET", "/bundles/install/42", "install 42", 200},
		{"HEAD", "/bundles/install/42", "", 404},
		{"POST", "/bundles/install/42", "", 404},
		{"GET", "/bundles/other/42", "", 404},
	} {
		w := httptest.NewRecorder()
		h(w, httptest.NewRequest(tc.method, tc.path, nil))
		if w.Code != tc.code || w.Header().Get("Selected") != tc.want {
			t.Errorf("%s %s returned %d %q", tc.method, tc.path, w.Code, w.Header().Get("Selected"))
		}
	}
}
