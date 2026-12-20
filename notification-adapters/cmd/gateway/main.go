// Notification gateway has no Docker access. Lifecycle management is a separate mode.
package main

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type route struct {
	Bindings    bool     `json:"validateBinding,omitempty"`
	EgressHosts []string `json:"egressHosts,omitempty"`
	ID          string   `json:"pluginId"`
	Version     string   `json:"pluginVersion"`
	Token       string   `json:"token"`
	Target      string   `json:"target"`
	Container   string   `json:"container"`
	Network     string   `json:"network"`
	Previous    *route   `json:"previous,omitempty"`
	Receipts    bool     `json:"receipts"`
}
type registry map[string]route

func readRoutes(path string) (registry, error) {
	b, e := os.ReadFile(path)
	if os.IsNotExist(e) {
		return registry{}, nil
	}
	if e != nil {
		return nil, e
	}
	var v registry
	e = json.Unmarshal(b, &v)
	return v, e
}
func saveRoutes(path string, r registry) error {
	b, e := json.Marshal(r)
	if e != nil {
		return e
	}
	f, e := os.CreateTemp(filepath.Dir(path), ".routes-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if e = f.Chmod(0600); e == nil {
		_, e = f.Write(b)
	}
	if e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e == nil {
		e = ce
	}
	if e != nil {
		return e
	}
	return os.Rename(f.Name(), path)
}
func gateway(path string) http.Handler {
	transport := &http.Transport{Proxy: nil, ResponseHeaderTimeout: 75 * time.Second, IdleConnTimeout: 30 * time.Second}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		switch r.URL.Path {
		case "/healthz", "/v1/manifest":
			if r.Method != "GET" {
				http.Error(w, "method", 405)
				return
			}
		case "/v1/validate", "/v1/send", "/v1/query-receipt", "/v1/validate-binding":
			if r.Method != "POST" {
				http.Error(w, "method", 405)
				return
			}
		default:
			http.NotFound(w, r)
			return
		}
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if token == "" || token == r.Header.Get("Authorization") {
			http.Error(w, "unauthorized", 401)
			return
		}
		routes, e := readRoutes(path)
		if e != nil {
			http.Error(w, "routes unavailable", 503)
			return
		}
		var found *route
		for _, v := range routes {
			if subtle.ConstantTimeCompare([]byte(token), []byte(v.Token)) == 1 {
				copy := v
				found = &copy
				break
			}
		}
		if found == nil {
			http.Error(w, "unauthorized", 401)
			return
		}
		if r.URL.Path == "/v1/query-receipt" && !found.Receipts {
			http.NotFound(w, r)
			return
		}
		if r.URL.Path == "/v1/validate-binding" && !found.Bindings {
			http.NotFound(w, r)
			return
		}
		target, e := url.Parse(found.Target)
		if e != nil || target.Scheme != "http" || target.Host == "" {
			http.Error(w, "route unavailable", 503)
			return
		}
		p := httputil.NewSingleHostReverseProxy(target)
		p.Transport = transport
		p.ErrorHandler = func(w http.ResponseWriter, _ *http.Request, _ error) { http.Error(w, "plugin unavailable", 502) }
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		p.ServeHTTP(w, r)
	})
}
func env(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}
func main() {
	if len(os.Args) != 2 {
		log.Fatal("usage: gateway serve | manager")
	}
	state := env("TP_GATEWAY_STATE", "/state")
	if e := os.MkdirAll(state, 0700); e != nil {
		log.Fatal(e)
	}
	var e error
	switch os.Args[1] {
	case "serve":
		go func() { log.Fatal(http.ListenAndServe(":5444", egress(filepath.Join(state, "routes.json")))) }()
		s := &http.Server{Addr: env("TP_GATEWAY_LISTEN", ":5443"), Handler: gateway(filepath.Join(state, "routes.json")), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second}
		if os.Getenv("TP_INSTALL_TEST_LOOPBACK") == "1" {
			if !strings.HasPrefix(s.Addr, "127.0.0.1:") {
				log.Fatal("test listener must be loopback")
			}
			e = s.ListenAndServe()
		} else {
			e = s.ListenAndServeTLS(env("TP_GATEWAY_CERT", "/run/identity.pem"), env("TP_GATEWAY_KEY", "/run/identity.pem"))
		}
	case "manager":
		e = runManager(state)
	default:
		e = errors.New("unknown mode")
	}
	if e != nil {
		log.Fatal(e)
	}
}
