// Restricted notification package installer. Never accepts a URL or command from clients.
package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"time"
)

type Selection struct {
	ID      string `json:"pluginId"`
	Version string `json:"pluginVersion"`
}
type Release struct {
	Selection
	OS, Arch, SHA256 string
}

var selectedRelease = Selection{"thingspanel.dingtalk", "1.0.1"}

func must(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
func read(path string) []byte { b, e := os.ReadFile(path); must(e); return b }
func writeNew(path string, b []byte, mode os.FileMode) {
	f, e := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	must(e)
	_, e = f.Write(b)
	must(e)
	must(f.Close())
}
func checksum(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

// One fixed profile per process, with its own trust root and state volume.
var executable = "dingtalk"
var socketName = "install.sock"
var listen = "127.0.0.1:5003"
var loopback = "127.0.0.1:45878"

func main() {
	switch os.Getenv("TP_INSTALL_PLUGIN") {
	case "", "dingtalk":
	case "wecom":
		executable = "wecom"
		selectedRelease = Selection{"thingspanel.wecom", "1.0.0"}
		socketName = "wecom.sock"
		listen = "127.0.0.1:5006"
		loopback = "127.0.0.1:45911"
		baseURL = "https://r.thingspanel.cn/downloads/notification/wecom/1.0.0/"
	case "aliyunvoice":
		executable = "aliyunvoice"
		selectedRelease = Selection{"thingspanel.aliyunvoice", "1.0.0"}
		socketName = "aliyunvoice.sock"
		listen = "127.0.0.1:5005"
		loopback = "127.0.0.1:45900"
		baseURL = "https://r.thingspanel.cn/downloads/notification/aliyunvoice/1.0.0/"
	case "aliyunsms":
		executable = "aliyunsms"
		selectedRelease = Selection{"thingspanel.aliyunsms", "1.0.2"}
		socketName = "aliyunsms.sock"
		listen = "127.0.0.1:5004"
		loopback = "127.0.0.1:45889"
		baseURL = "https://r.thingspanel.cn/downloads/notification/aliyunsms/1.0.2/"
	default:
		log.Fatal("unknown plugin profile")
	}

	if len(os.Args) == 3 && os.Args[1] == "keygen" {
		pub, priv, e := ed25519.GenerateKey(rand.Reader)
		must(e)
		writeNew(os.Args[2], priv, 0600)
		writeNew(os.Args[2]+".pub", pub, 0644)
		return
	}
	if len(os.Args) == 7 && os.Args[1] == "pack" {
		private := read(os.Args[2])
		if len(private) != ed25519.PrivateKeySize {
			log.Fatal("invalid signing key")
		}
		binary := read(os.Args[3])
		dir := os.Args[4]
		must(os.Mkdir(dir, 0755))
		meta, e := json.Marshal(Release{selectedRelease, os.Args[5], os.Args[6], checksum(binary)})
		must(e)
		writeNew(filepath.Join(dir, "release.json"), meta, 0644)
		writeNew(filepath.Join(dir, "release.sig"), ed25519.Sign(private, meta), 0644)
		writeNew(filepath.Join(dir, executable), binary, 0644)
		return
	}
	if len(os.Args) != 5 || os.Args[1] != "serve" {
		log.Fatal("keygen KEY | pack KEY BINARY OUTPUT GOOS GOARCH | serve PUBLIC_KEY CATALOG STATE")
	}
	m := &manager{pub: read(os.Args[2]), catalog: os.Args[3], state: os.Args[4]}
	must(os.MkdirAll(m.state, 0700))
	m.addr = listen
	m.origin = "https://notification-" + executable + ":5443"
	if os.Getenv("TP_INSTALL_TEST_LOOPBACK") == "1" {
		m.addr = loopback
		m.origin = "http://" + m.addr
	}
	dir := os.Getenv("TP_INSTALL_SOCKET_DIR")
	if dir == "" {
		dir = m.state
	}
	socket := filepath.Join(dir, socketName)
	if c, e := net.DialTimeout("unix", socket, time.Second); e == nil {
		c.Close()
		log.Fatal("installer already running")
	}
	if st, e := os.Lstat(socket); e == nil && st.Mode()&os.ModeSocket != 0 {
		must(os.Remove(socket))
	}
	listener, e := net.Listen("unix", socket)
	must(e)
	must(os.Chmod(socket, 0600))
	defer listener.Close()
	if m.origin != "http://"+m.addr {
		target, _ := url.Parse("http://" + m.addr)
		proxy := httputil.NewSingleHostReverseProxy(target)
		tlsServer := &http.Server{Addr: ":5443", Handler: proxy, ReadHeaderTimeout: 5 * time.Second}
		go func() { must(tlsServer.ListenAndServeTLS("/run/identity.pem", "/run/identity.pem")) }()
	}
	must(m.restore())
	done := make(chan os.Signal, 1)
	signal.Notify(done, os.Interrupt, syscall.SIGTERM)
	server := &http.Server{Handler: m, ReadTimeout: 5 * time.Second, WriteTimeout: 85 * time.Second}
	go func() {
		if err := server.Serve(listener); err != nil && err != http.ErrServerClosed {
			log.Print(err)
			done <- syscall.SIGTERM
		}
	}()
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			server.Close()
			m.mu.Lock()
			m.stop()
			m.mu.Unlock()
			return
		case <-ticker.C:
			m.mu.Lock()
			if m.cmd != nil && !m.healthy() {
				m.stop()
				if e := m.start(); e != nil {
					log.Print("restart failed")
				}
			}
			m.mu.Unlock()
		}
	}
}

type manager struct {
	mu                                  sync.Mutex
	pub                                 ed25519.PublicKey
	catalog, state, addr, origin, token string
	cmd                                 *exec.Cmd
	legacy                              bool
}

func (m *manager) verified() ([]byte, error) {
	return m.verifySelection(selectedRelease)
}

var legacySMS = Selection{"thingspanel.aliyunsms", "1.0.1"}

func (m *manager) verifySelection(expected Selection) ([]byte, error) {
	get := func(name string) ([]byte, error) { return os.ReadFile(filepath.Join(m.catalog, name)) }
	meta, e := get("release.json")
	if e != nil {
		return nil, e
	}
	sig, e := get("release.sig")
	var release Release
	if e != nil || len(m.pub) != ed25519.PublicKeySize || !ed25519.Verify(m.pub, meta, sig) || json.Unmarshal(meta, &release) != nil || release.Selection != expected || release.OS != runtime.GOOS || release.Arch != runtime.GOARCH {
		return nil, errors.New("invalid release")
	}
	b, e := get(executable)
	if e != nil || checksum(b) != release.SHA256 {
		return nil, errors.New("invalid executable")
	}
	return b, nil
}
func (m *manager) healthy() bool {
	req, _ := http.NewRequest("GET", "http://"+m.addr+"/healthz", nil)
	req.Header.Set("Authorization", "Bearer "+m.token)
	client := http.Client{Timeout: time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	r, e := client.Do(req)
	if e != nil {
		return false
	}
	defer r.Body.Close()
	return r.StatusCode == 200
}
func (m *manager) stop() {
	if m.cmd != nil {
		m.cmd.Process.Kill()
		m.cmd.Wait()
		m.cmd = nil
	}
}
func (m *manager) ensureToken() error {
	path := filepath.Join(m.state, "service-token")
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		raw := make([]byte, 32)
		if _, err = rand.Read(raw); err != nil {
			return err
		}
		b = []byte(hex.EncodeToString(raw))
		if err = os.WriteFile(path, b, 0600); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if len(b) != 64 {
		return errors.New("invalid service token")
	}
	m.token = string(b)
	return nil
}
func (m *manager) restore() error {
	if _, err := os.Stat(filepath.Join(m.state, "installed")); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if selectedRelease.ID == legacySMS.ID {
		cached := manager{catalog: filepath.Join(m.state, "signed-"+legacySMS.Version), pub: m.pub}
		old, err := cached.verifySelection(legacySMS)
		if err == nil {
			installed, err := os.ReadFile(filepath.Join(m.state, "installed"))
			m.legacy = err == nil && bytes.Equal(installed, old)
		}
	}
	return m.start()
}
func (m *manager) uninstall() error {
	path := filepath.Join(m.state, "installed")
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	m.stop()
	m.token = ""
	if err := os.Remove(filepath.Join(m.state, "service-token")); err != nil && !os.IsNotExist(err) {
		return err
	}
	m.legacy = false
	if selectedRelease.ID == legacySMS.ID {
		if err := os.RemoveAll(filepath.Join(m.state, "signed-"+legacySMS.Version)); err != nil {
			return err
		}
	}
	return os.RemoveAll(filepath.Join(m.state, "signed-"+selectedRelease.Version))
}
func (m *manager) start() error {
	if err := m.ensureToken(); err != nil {
		return err
	}
	if m.cmd != nil && m.healthy() {
		return nil
	}
	var binary []byte
	var e error
	if m.legacy {
		cached := manager{catalog: filepath.Join(m.state, "signed-"+legacySMS.Version), pub: m.pub}
		binary, e = cached.verifySelection(legacySMS)
	} else {
		binary, e = m.packageBytes()
	}
	if e != nil {
		return e
	}
	return m.launch(binary)
}
func (m *manager) launch(binary []byte) error {
	file, e := os.CreateTemp(m.state, ".install-")
	if e != nil {
		return e
	}
	defer os.Remove(file.Name())
	_, e = file.Write(binary)
	if err := file.Close(); err != nil {
		return err
	}
	if e != nil {
		return e
	}
	if e = os.Chmod(file.Name(), 0700); e != nil {
		return e
	}
	path := filepath.Join(m.state, "installed")
	m.stop()
	if e = os.Rename(file.Name(), path); e != nil {
		return e
	}
	cmd := exec.Command(path)
	cmd.Env = []string{"NOTIFICATION_PLUGIN_LISTEN=" + m.addr, "NOTIFICATION_PLUGIN_TOKEN=" + m.token}
	if e = cmd.Start(); e != nil {
		os.Remove(path)
		return e
	}
	m.cmd = cmd
	for i := 0; i < 50; i++ {
		if m.healthy() {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	m.stop()
	os.Remove(path)
	return errors.New("adapter not ready")
}
func (m *manager) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != "POST" || (r.URL.Path != "/install" && r.URL.Path != "/uninstall") {
		http.NotFound(w, r)
		return
	}
	var selection Selection
	raw, e := io.ReadAll(http.MaxBytesReader(w, r.Body, 1024))
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if e != nil || decoder.Decode(&selection) != nil || decoder.Decode(new(any)) != io.EOF || (selection != selectedRelease && !(r.URL.Path == "/uninstall" && selection == legacySMS && selectedRelease.ID == legacySMS.ID)) {
		http.Error(w, "invalid release", 400)
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if r.URL.Path == "/uninstall" {
		if err := m.uninstall(); err != nil {
			http.Error(w, "uninstall failed", 503)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if m.legacy {
		// Verify the new package before interrupting a working legacy process.
		var binary []byte
		binary, e = m.packageBytes()
		if e == nil {
			if e = m.launch(binary); e == nil {
				m.legacy = false
			} else {
				_ = m.start()
			}
		}
	} else {
		e = m.start()
	}
	if e != nil {
		log.Print(e)
		http.Error(w, "installation failed", 503)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"origin": m.origin, "token": m.token})
}
