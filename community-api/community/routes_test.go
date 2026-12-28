package community

import (
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"encore.dev"
	host "project/pkg/community"
	"project/pkg/endpoint"
	"project/router"
)

// Read the declarations that Encore consumes, then invoke the compiled Go
// methods. Only the framework's request metadata and business effects are faked.
func TestGeneratedOperations(t *testing.T) {
	ops := router.Patterns()
	scope := endpoint.NewScope()
	for _, op := range ops {
		scope.Handle(op.Method, op.Path, func(c *endpoint.Call) {
			c.Header("Selected", op.Method+" "+c.FullPath())
			for _, segment := range strings.Split(op.Path, "/") {
				if strings.HasPrefix(segment, ":") && c.Param(segment[1:]) != "sample-"+segment[1:] {
					t.Errorf("missing parameter %s on %s", segment, op.Path)
				}
				if strings.HasPrefix(segment, "*") && c.Param(segment[1:]) != "/nested/item" {
					t.Errorf("invalid wildcard on %s", op.Path)
				}
			}
		})
	}
	bound, err := host.Bind(scope.Operations(), routeSignature)
	if err != nil {
		t.Fatal(err)
	}
	var current encore.Request
	s := &Service{runtime: &host.Runtime{Handlers: bound}, currentRequest: func() *encore.Request { return &current }}
	file, err := parser.ParseFile(token.NewFileSet(), "routes.go", nil, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	raw := map[string]http.HandlerFunc{}
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Doc == nil {
			continue
		}
		fields := strings.Fields(fn.Doc.List[0].Text)
		if len(fields) != 6 || strings.Join(fields[:4], " ") != "//encore:api public raw sensitive" {
			t.Fatalf("unexpected exposure of %s", fn.Name)
		}
		h := reflect.ValueOf(s).MethodByName(fn.Name.Name).Interface().(func(http.ResponseWriter, *http.Request))
		for _, verb := range strings.Split(strings.TrimPrefix(fields[4], "method="), ",") {
			key := verb + " " + strings.TrimPrefix(fields[5], "path=")
			if raw[key] != nil {
				t.Fatalf("duplicate %s", key)
			}
			raw[key] = h
		}
	}
	used := map[string]bool{}
	for _, op := range ops {
		key := op.Method + " " + op.Path
		parts := strings.Split(op.Path, "/")
		current.PathParams = nil
		for i, segment := range parts {
			if strings.HasPrefix(segment, ":") {
				parts[i] = "sample-" + segment[1:]
				current.PathParams = append(current.PathParams, encore.PathParam{Name: segment[1:], Value: parts[i]})
			} else if strings.HasPrefix(segment, "*") {
				parts[i] = "nested/item"
				current.PathParams = append(current.PathParams, encore.PathParam{Name: segment[1:], Value: parts[i]})
			}
		}
		target := key
		if raw[target] == nil {
			for i := len(parts) - 1; i > 0; i-- {
				candidate := op.Method + " " + strings.Join(parts[:i], "/") + "/*suffix"
				if raw[candidate] != nil {
					target = candidate
					break
				}
			}
		}
		if raw[target] == nil {
			t.Fatalf("missing %s", key)
		}
		used[target] = true
		w := httptest.NewRecorder()
		raw[target](w, httptest.NewRequest(op.Method, strings.Join(parts, "/"), nil))
		if got := w.Header().Get("Selected"); got != key {
			t.Errorf("%s selected %q (%d)", key, got, w.Code)
		}
	}
	for key := range raw {
		if !used[key] {
			t.Errorf("unaccounted endpoint %s", key)
		}
	}
	if _, err := host.Bind(ops[1:], routeSignature); err == nil {
		t.Fatal("accepted a stale generated binding")
	}
}

// Production installs global Prometheus collectors once per process.
var testOperations = sync.OnceValues(router.NewOperations)

func TestCommunityBoundaries(t *testing.T) {
	t.Chdir("../..")
	t.Setenv("NOTIFICATION_MEMBER_READER_TOKEN", strings.Repeat("t", 32))
	t.Setenv("NOTIFICATION_MEMBER_READER_DEPLOYMENTS", "deployment-a")
	t.Setenv("GOTP_AUTOMATION_TOKEN", strings.Repeat("a", 32))
	t.Setenv("GOTP_AUTOMATION_DEPLOYMENT_ID", "deployment-a")
	t.Setenv("TP_MARKETINSTALL_OWNER", "encore")
	t.Setenv("TP_MARKETINSTALL_PROVIDER_TOKEN", strings.Repeat("p", 32))
	ops, err := testOperations()
	if err != nil {
		t.Fatal(err)
	}
	handlers, err := host.Bind(ops, routeSignature)
	if err != nil {
		t.Fatal(err)
	}
	s := &Service{runtime: &host.Runtime{Handlers: handlers}, currentRequest: func() *encore.Request {
		return &encore.Request{PathParams: encore.PathParams{{Name: "id", Value: "member-a"}}}
	}}
	for _, tc := range []struct {
		method, path string
		serve        http.HandlerFunc
		status       int
	}{
		{"GET", "/api/v1/notification/source-members/member-a", s.CommunityNotificationSourceMembersId, 401},
		{"GET", "/internal/automation/devices", s.CommunityInternalAutomationDevices, 401},
		{"POST", "/internal/market-install/authorize", s.CommunityInternalMarketInstallAuthorize, 403},
		{"POST", "/api/v1/plugin/commands/claim", s.CommunityPluginCommandsClaim, 503},
		{"POST", "/api/v1/plugin/commands/complete", s.CommunityPluginCommandsComplete, 503},
		{"GET", "/api/v1/plugin/commands/claim", s.CommunityPluginCommandsClaim, 404},
		{"POST", "/api/v1/file/up", s.CommunityFileUp, 401},
		{"GET", "/api/v1/events", s.CommunityEvents, 401},
		{"GET", "/api/v1/board/home", s.CommunityBoardSuffix, 401},
		{"GET", "/health", s.CommunityBoardSuffix, 404},
		{"GET", "/api/v1/user/../board/home", s.CommunityUserSuffix, 400},
	} {
		w := httptest.NewRecorder()
		tc.serve(w, httptest.NewRequest(tc.method, tc.path, nil))
		if w.Code != tc.status {
			t.Errorf("%s %s returned %d want %d", tc.method, tc.path, w.Code, tc.status)
		}
	}

	// An actual HTTP upgrade must survive the raw wildcard and middleware.
	ws := httptest.NewServer(http.HandlerFunc(s.CommunityDeviceOnlineStatusSuffix))
	defer ws.Close()
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(ws.URL, "http")+"/api/v1/device/online/status/ws/batch", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err = conn.WriteJSON(map[string]any{"device_ids": []string{"device"}}); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, frame, err := conn.ReadMessage()
	if err != nil || !strings.Contains(string(frame), "authentication failed") {
		t.Fatalf("unexpected WS authentication frame %q, %v", frame, err)
	}

	t.Chdir(t.TempDir())
	if err := os.MkdirAll("files/nested", 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("files/nested/example.txt", []byte("012345"), 0600); err != nil {
		t.Fatal(err)
	}
	s.currentRequest = func() *encore.Request {
		return &encore.Request{PathParams: encore.PathParams{{Name: "filepath", Value: "nested/example.txt"}}}
	}
	req := httptest.NewRequest("GET", "/files/nested/example.txt", nil)
	req.Header.Set("Range", "bytes=1-3")
	w := httptest.NewRecorder()
	s.CommunityFilesFilepath(w, req)
	if w.Code != 206 || w.Body.String() != "123" {
		t.Fatalf("file range %d: %q", w.Code, w.Body.String())
	}
}
