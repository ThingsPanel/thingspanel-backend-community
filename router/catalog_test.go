package router

import (
	"net/http/httptest"
	"os"
	"project/pkg/endpoint"
	"strings"
	"testing"
)

// Exercise the complete method table without invoking any business handlers.
// A new literal next to a path parameter must not steal a sibling operation.
func TestCommunityOperationSelection(t *testing.T) {
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(".."); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(cwd); err != nil {
			t.Error(err)
		}
	})
	t.Setenv("AUTOMATION_COMPAT_MODE", "")
	routes := RouterInit().Routes()
	mux := endpoint.NewCatalog()
	for _, route := range routes {
		mux.Handle(route.Method, route.Path, func(c *endpoint.Call) {
			c.Header("Selected", c.FullPath())
			for _, part := range strings.Split(route.Path, "/") {
				if strings.HasPrefix(part, ":") && c.Param(part[1:]) != "sample-id" {
					t.Errorf("missing path parameter %s in %s", part, route.Path)
				}
			}
		})
	}
	retired := httptest.NewRecorder()
	mux.ServeHTTP(retired, httptest.NewRequest("POST", "/api/v1/device/auth", nil))
	if retired.Header().Get("Selected") != "" {
		t.Fatal("community must not expose template-secret device authentication")
	}
	for _, route := range routes {
		parts := strings.Split(route.Path, "/")
		for i, part := range parts {
			if strings.HasPrefix(part, ":") {
				parts[i] = "sample-id"
			}
			if strings.HasPrefix(part, "*") {
				parts[i] = "path/to/asset"
			}
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(route.Method, strings.Join(parts, "/"), nil))
		if got := w.Header().Get("Selected"); got != route.Path {
			t.Errorf("%s %s selected %q (HTTP %d)", route.Method, route.Path, got, w.Code)
		}
	}
}
