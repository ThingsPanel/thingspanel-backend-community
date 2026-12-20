package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encore.app/notification-adapters/catalog"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type manager struct {
	mu       sync.Mutex
	state    string
	store    *catalog.Store
	routes   registry
	metadata map[string]catalog.Entry
}

func docker(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	b, e := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
	if e != nil {
		op := strings.Join(args[:min(2, len(args))], " ")
		log.Printf("notification Docker %s failed: %v %.400s", op, e, b)
		return "", fmt.Errorf("docker %s failed: %w: %.400s", op, e, b)
	}
	return strings.TrimSpace(string(b)), nil
}
func runManager(state string) error {
	s, e := catalog.New(env("TP_CATALOG_URL", "/catalog"), env("TP_CATALOG_PUBLIC_KEY", "/run/catalog.pub"), filepath.Join(state, "catalog"))
	if e != nil {
		return e
	}
	r, e := readRoutes(filepath.Join(state, "routes.json"))
	if e != nil {
		return e
	}
	m := &manager{state: state, store: s, routes: r, metadata: map[string]catalog.Entry{}}
	for id, v := range r {
		entry, executable, err := s.Restore(v.ID, v.Version)
		if err != nil {
			m.remove(v)
			delete(r, id)
			continue
		}
		m.metadata[v.ID+"@"+v.Version] = entry
		m.connect(v)
		if _, err := docker("start", v.Container); err != nil {
			if _, existsErr := docker("inspect", v.Container); existsErr != nil {
				replacement, rebuildErr := m.launch(entry, executable, v.Token)
				if rebuildErr == nil {
					replacement.Previous = v.Previous
					r[id] = replacement
					m.remove(v)
					continue
				}
				log.Printf("restore %s failed: %v", id, rebuildErr)
			} else {
				log.Printf("start %s failed: %v", id, err)
			}
			continue
		}
		ip, err := docker("inspect", "--format", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", v.Container)
		if err != nil {
			log.Printf("inspect %s failed: %v", id, err)
			continue
		}
		v.Target = "http://" + ip + ":8080"
		r[id] = v
	}
	if e = saveRoutes(filepath.Join(state, "routes.json"), r); e != nil {
		return e
	}
	socket := filepath.Join(env("TP_INSTALL_SOCKET_DIR", state), "generic.sock")
	if c, e := net.DialTimeout("unix", socket, time.Second); e == nil {
		c.Close()
		return fmt.Errorf("manager already active")
	}
	os.Remove(socket)
	l, e := net.Listen("unix", socket)
	if e != nil {
		return e
	}
	defer l.Close()
	m.interruptProgress()
	if e = os.Chmod(socket, 0600); e != nil {
		return e
	}
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			m.mu.Lock()
			_, _ = m.store.List(context.Background())
			m.reconcile()
			for _, v := range m.routes {
				m.connect(v)
			}
			m.mu.Unlock()
		}
	}()
	return (&http.Server{Handler: m, ReadHeaderTimeout: 5 * time.Second}).Serve(l)
}
func (m *manager) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == "GET" && r.URL.Path == "/progress" {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(m.progress())
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if r.Method == "GET" && r.URL.Path == "/catalog" {
		items, e := m.store.List(r.Context())
		if e != nil {
			items = []catalog.Entry{}
		}
		m.reconcile()
		seen := map[string]bool{}
		for _, entry := range items {
			seen[entry.PluginID+"@"+entry.PluginVersion] = true
		}
		for _, v := range m.routes {
			if !seen[v.ID+"@"+v.Version] {
				if entry, ok := m.metadata[v.ID+"@"+v.Version]; ok {
					entry.Disabled = true
					items = append(items, entry)
				}
			}
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"items": items})
		return
	}
	if r.Method != "POST" || (r.URL.Path != "/install" && r.URL.Path != "/uninstall") {
		http.NotFound(w, r)
		return
	}
	var s struct {
		ID      string `json:"pluginId"`
		Version string `json:"pluginVersion"`
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	d.DisallowUnknownFields()
	if d.Decode(&s) != nil || d.Decode(new(any)) != io.EOF {
		http.Error(w, "invalid selection", 400)
		return
	}
	p := progress{ID: s.ID, Version: s.Version}
	final := "failed"
	defer func() { m.mark(p, final) }()
	old, exists := m.routes[s.ID]
	if r.URL.Path == "/uninstall" {
		m.mark(p, "removing")
		if exists && old.Version != s.Version {
			http.Error(w, "installed version changed", 409)
			return
		}
		if exists {
			delete(m.routes, s.ID)
			if e := saveRoutes(filepath.Join(m.state, "routes.json"), m.routes); e != nil {
				m.routes[s.ID] = old
				http.Error(w, "persistence failed", 503)
				return
			}
			m.remove(old)
		}
		final = "removed"
		w.WriteHeader(204)
		return
	}
	m.mark(p, "verifying")
	entry, b, e := m.store.Fetch(r.Context(), s.ID, s.Version)
	if e != nil && exists && old.Previous != nil && old.Previous.Version == s.Version && old.Previous.ID == s.ID {
		entry, b, e = m.store.Restore(s.ID, s.Version)
	}
	if e != nil {
		http.Error(w, "package verification failed", 503)
		return
	}
	if r.Context().Err() != nil {
		http.Error(w, "installation request canceled", 408)
		return
	}
	if exists && old.Version == s.Version {
		final = "routed"
		origin := "https://notification-gateway:5443"
		if os.Getenv("TP_INSTALL_TEST_LOOPBACK") == "1" {
			origin = "http://127.0.0.1:45930"
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"origin": origin, "token": old.Token})
		return
	}
	token := old.Token
	if token == "" {
		raw := make([]byte, 32)
		if _, e = rand.Read(raw); e != nil {
			http.Error(w, "entropy unavailable", 503)
			return
		}
		token = hex.EncodeToString(raw)
	}
	m.mark(p, "starting")
	candidate, e := m.launch(entry, b, token)
	if e != nil {
		http.Error(w, "candidate failed: "+e.Error(), 503)
		return
	}
	if r.Context().Err() != nil {
		m.remove(candidate)
		http.Error(w, "installation request canceled", 408)
		return
	}
	if exists {
		copy := old
		copy.Previous = nil
		candidate.Previous = &copy
	}
	if m.metadata == nil {
		m.metadata = map[string]catalog.Entry{}
	}
	m.metadata[s.ID+"@"+s.Version] = entry
	m.routes[s.ID] = candidate
	if e = saveRoutes(filepath.Join(m.state, "routes.json"), m.routes); e != nil {
		if exists {
			m.routes[s.ID] = old
		} else {
			delete(m.routes, s.ID)
		}
		m.remove(candidate)
		http.Error(w, "persistence failed", 503)
		return
	}
	final = "routed"
	if exists {
		m.remove(old)
	}
	w.Header().Set("Content-Type", "application/json")
	origin := "https://notification-gateway:5443"
	if os.Getenv("TP_INSTALL_TEST_LOOPBACK") == "1" {
		origin = "http://127.0.0.1:45930"
	}
	json.NewEncoder(w).Encode(map[string]string{"origin": origin, "token": token})
}

const ownerLabel = "io.thingspanel.notification.instance"

func (m *manager) owner() (string, error) {
	path := filepath.Join(m.state, "instance-id")
	b, e := os.ReadFile(path)
	if e == nil && len(b) == 64 {
		return string(b), nil
	}
	if e != nil && !os.IsNotExist(e) {
		return "", e
	}
	raw := make([]byte, 32)
	if _, e = rand.Read(raw); e != nil {
		return "", e
	}
	b = []byte(hex.EncodeToString(raw))
	if e = os.WriteFile(path, b, 0600); e != nil {
		return "", e
	}
	return string(b), nil
}
func (m *manager) owned(kind, name string) bool {
	owner, e := m.owner()
	if e != nil {
		return false
	}
	format := fmt.Sprintf(`{{index .Labels %q}}`, ownerLabel)
	if kind == "container" {
		format = fmt.Sprintf(`{{index .Config.Labels %q}}`, ownerLabel)
	}
	v, e := docker(kind, "inspect", "--format", format, name)
	return e == nil && v == owner
}
func (m *manager) remove(v route) {
	if m.owned("container", v.Container) {
		docker("rm", "-f", v.Container)
	}
	if m.owned("container", v.Container+"-stage") {
		docker("rm", "-f", v.Container+"-stage")
	}
	if m.owned("volume", v.Container) {
		docker("volume", "rm", v.Container)
	}
	if m.owned("network", v.Network) {
		docker("network", "disconnect", "-f", v.Network, env("TP_GATEWAY_CONTAINER", "notification-gateway"))
		docker("network", "disconnect", "-f", v.Network, env("TP_MANAGER_CONTAINER", "notification-manager"))
		docker("network", "rm", v.Network)
	}
}

func (m *manager) launch(entry catalog.Entry, b []byte, token string) (route, error) {
	owner, ownerErr := m.owner()
	if ownerErr != nil {
		return route{}, ownerErr
	}
	sum := sha256.Sum256([]byte(entry.PluginID + entry.PluginVersion + time.Now().String()))
	name := "tp-notify-" + hex.EncodeToString(sum[:8])
	v := route{EgressHosts: entry.EgressHosts, ID: entry.PluginID, Version: entry.PluginVersion, Token: token, Container: name, Network: name}
	var ui struct {
		ValidateBinding bool `json:"validateBinding"`
	}
	_ = json.Unmarshal(entry.UI, &ui)
	v.Bindings = ui.ValidateBinding
	gatewayContainer := env("TP_GATEWAY_CONTAINER", "notification-gateway")
	image, e := docker("image", "inspect", "--format", "{{.Id}}", env("TP_PLUGIN_IMAGE", "alpine:3.21"))
	if e != nil {
		return v, e
	}
	if _, e = createPluginNetwork(v.Network, owner); e != nil {
		return v, e
	}
	defer func() {
		if e != nil {
			m.remove(v)
		}
	}()
	if _, e = docker("network", "connect", v.Network, gatewayContainer); e != nil {
		return v, e
	}
	if _, e = docker("network", "connect", v.Network, env("TP_MANAGER_CONTAINER", "notification-manager")); e != nil {
		return v, e
	}
	if _, e = docker("volume", "create", "--label", ownerLabel+"="+owner, name); e != nil {
		return v, e
	}
	if _, e = docker("create", "--label", ownerLabel+"="+owner, "--name", name+"-stage", "--mount", "type=volume,source="+name+",target=/payload", image, "/bin/true"); e != nil {
		return v, e
	}
	args := []string{"create", "--label", ownerLabel + "=" + owner, "--name", name, "--network", v.Network, "--read-only", "--user", "65532:65532", "--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--pids-limit", "64", "--memory", "128m", "--cpus", "0.5", "--restart", "unless-stopped", "--tmpfs", "/tmp:rw,noexec,nosuid,size=16m", "-e", "NOTIFICATION_PLUGIN_LISTEN=0.0.0.0:8080", "-e", "NOTIFICATION_PLUGIN_TOKEN=" + token, "-e", "HTTPS_PROXY=http://plugin:" + proxyToken(token) + "@" + gatewayContainer + ":5444", "--mount", "type=volume,source=" + name + ",target=/payload,readonly", "--entrypoint", "/payload/plugin", image}
	if _, e = docker(args...); e != nil {
		return v, e
	}
	f, err := os.CreateTemp(m.state, "binary-")
	if err != nil {
		e = err
		return v, e
	}
	defer os.Remove(f.Name())
	_, e = f.Write(b)
	f.Close()
	if e != nil {
		return v, e
	}
	os.Chmod(f.Name(), 0755)
	if _, e = docker("cp", f.Name(), name+"-stage:/payload/plugin"); e != nil {
		return v, e
	}
	docker("rm", name+"-stage")
	if _, e = docker("start", name); e != nil {
		return v, e
	}
	ip, err := docker("inspect", "--format", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", name)
	if err != nil {
		e = err
		return v, e
	}
	v.Target = "http://" + ip + ":8080"
	client := &http.Client{Timeout: time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for i := 0; i < 50; i++ {
		req, _ := http.NewRequest("GET", v.Target+"/v1/manifest", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := client.Do(req)
		if err == nil {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 65537))
			resp.Body.Close()
			if resp.StatusCode == 200 {
				digest := sha256.Sum256([]byte(strings.TrimSpace(string(body))))
				if hex.EncodeToString(digest[:]) != entry.ManifestSHA256 {
					e = fmt.Errorf("manifest digest mismatch")
					return v, e
				}
				var manifest struct {
					ID           string `json:"plugin_id"`
					Version      string `json:"plugin_version"`
					Capabilities struct {
						Receipts bool `json:"delivery_receipts"`
					} `json:"capabilities"`
				}
				if json.Unmarshal(body, &manifest) != nil || manifest.ID != v.ID || manifest.Version != v.Version {
					e = fmt.Errorf("manifest identity mismatch")
					return v, e
				}
				healthReq, _ := http.NewRequest("GET", v.Target+"/healthz", nil)
				healthReq.Header.Set("Authorization", "Bearer "+token)
				hr, he := client.Do(healthReq)
				if he != nil {
					time.Sleep(100 * time.Millisecond)
					continue
				}
				hr.Body.Close()
				if hr.StatusCode != 200 {
					time.Sleep(100 * time.Millisecond)
					continue
				}
				v.Receipts = manifest.Capabilities.Receipts
				return v, nil
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	e = fmt.Errorf("plugin startup timed out")
	return v, e
}

func (m *manager) connect(v route) {
	if !m.owned("network", v.Network) {
		return
	}
	docker("network", "connect", v.Network, env("TP_GATEWAY_CONTAINER", "notification-gateway"))
	docker("network", "connect", v.Network, env("TP_MANAGER_CONTAINER", "notification-manager"))
}
func (m *manager) reconcile() {
	removed := []route{}
	for id, v := range m.routes {
		if m.store.IsRevoked(v.ID, v.Version) {
			delete(m.routes, id)
			removed = append(removed, v)
		}
	}
	if len(removed) > 0 {
		if err := saveRoutes(filepath.Join(m.state, "routes.json"), m.routes); err != nil {
			for _, v := range removed {
				m.routes[v.ID] = v
			}
			return
		}
		for _, v := range removed {
			m.remove(v)
		}
	}
}

// Small explicit subnets avoid exhausting Docker's default bridge pool when
// several platforms and candidate versions coexist. Docker checks overlap with
// every existing network. Retry only that known collision, never other errors.
func createPluginNetwork(name, owner string) (string, error) {
	for attempt := 0; attempt < 32; attempt++ {
		var b [3]byte
		if _, err := rand.Read(b[:]); err != nil {
			return "", err
		}
		subnet := fmt.Sprintf("10.%d.%d.%d/29", 64+int(b[0])%64, b[1], int(b[2]/8)*8)
		out, err := docker("network", "create", "--label", ownerLabel+"="+owner, "--internal", "--subnet", subnet, name)
		if err == nil {
			return out, nil
		}
		if !strings.Contains(err.Error(), "Pool overlaps") && !strings.Contains(err.Error(), "pool overlaps") {
			return "", err
		}
	}
	return "", fmt.Errorf("notification network allocation exhausted after 32 checked candidates")
}
