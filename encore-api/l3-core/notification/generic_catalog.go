package notification

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"
)

type genericCatalogUI struct {
	Simulation struct {
		ConfigField string          `json:"configField"`
		Equals      json.RawMessage `json:"equals"`
	} `json:"simulation"`
	QueryReceipt    bool `json:"queryReceipt"`
	ValidateBinding bool `json:"validateBinding"`
	Recipient       struct {
		Fixed *struct {
			Kind    string `json:"kind"`
			Address string `json:"address"`
		} `json:"fixed"`
	} `json:"recipient"`
	Templates struct {
		ConfigField string `json:"configField"`
	} `json:"templates"`
}
type genericCatalogEntry struct {
	UI             genericCatalogUI `json:"ui"`
	PluginID       string           `json:"pluginId"`
	PluginVersion  string           `json:"pluginVersion"`
	ManifestSHA256 string           `json:"manifestSha256"`
	Disabled       bool             `json:"disabled,omitempty"`
}

var genericID = regexp.MustCompile(`^[a-z][a-z0-9_-]*(\.[a-z][a-z0-9_-]*)+$`)
var genericVersion = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

func genericSelection(s installSelection) bool {
	switch s.ID {
	case "thingspanel.legacywebhook", "thingspanel.smtp", "thingspanel.email", "thingspanel.unipush", "thingspanel.webhook", "thingspanel.wecom", "thingspanel.dingtalk", "thingspanel.aliyunsms", "thingspanel.aliyunvoice":
		return false
	}
	return len(s.ID) <= 80 && genericID.MatchString(s.ID) && genericVersion.MatchString(s.Version)
}
func genericSocket() string {
	s := os.Getenv("NOTIFICATION_INSTALL_SOCKET")
	if s == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(s), "generic.sock")
}
func getManagerDocument(ctx context.Context, path string) (json.RawMessage, error) {
	socket := genericSocket()
	if socket == "" {
		return nil, ErrManagementUnavailable
	}
	transport := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}
	defer transport.CloseIdleConnections()
	client := http.Client{Transport: transport, Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://localhost"+path, nil)
	if err != nil {
		return nil, err
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 2<<20))
	if err != nil || res.StatusCode != 200 {
		return nil, ErrManagementUnavailable
	}
	return raw, nil
}

type installationProgress struct {
	ID        string `json:"pluginId"`
	Version   string `json:"pluginVersion"`
	Stage     string `json:"stage"`
	UpdatedAt int64  `json:"updatedAt"`
}

func fetchGenericCatalogUncached(ctx context.Context) (json.RawMessage, []genericCatalogEntry, error) {
	raw, err := getManagerDocument(ctx, "/catalog")
	if err != nil {
		return nil, nil, err
	}
	var catalog struct {
		Items []genericCatalogEntry `json:"items"`
	}
	if json.Unmarshal(raw, &catalog) != nil {
		return nil, nil, ErrManagementUnavailable
	}
	seen := make(map[string]bool)
	for _, e := range catalog.Items {
		key := e.PluginID + "@" + e.PluginVersion
		_, digestErr := hex.DecodeString(e.ManifestSHA256)
		if seen[key] || digestErr != nil {
			return nil, nil, ErrManagementUnavailable
		}
		seen[key] = true
		if !genericSelection(installSelection{e.PluginID, e.PluginVersion}) || len(e.ManifestSHA256) != 64 {
			return nil, nil, ErrManagementUnavailable
		}
	}
	return raw, catalog.Items, nil
}

var genericCatalogCache = struct {
	sync.Mutex
	socket  string
	expires time.Time
	raw     json.RawMessage
	entries []genericCatalogEntry
	err     error
}{}

// Cache both positive metadata and short failures; polling never refreshes the
// manager more than once per cache interval, including across tenant requests.
func fetchGenericCatalog(ctx context.Context) (json.RawMessage, []genericCatalogEntry, error) {
	genericCatalogCache.Lock()
	defer genericCatalogCache.Unlock()
	socket := genericSocket()
	if socket == genericCatalogCache.socket && time.Now().Before(genericCatalogCache.expires) {
		return genericCatalogCache.raw, genericCatalogCache.entries, genericCatalogCache.err
	}
	raw, entries, err := fetchGenericCatalogUncached(ctx)
	ttl := 30 * time.Second
	if err != nil {
		ttl = 5 * time.Second
	}
	genericCatalogCache.socket = socket
	genericCatalogCache.expires = time.Now().Add(ttl)
	genericCatalogCache.raw = raw
	genericCatalogCache.entries = entries
	genericCatalogCache.err = err
	return raw, entries, err
}

func selectedGenericEntry(ctx context.Context, s installSelection) (genericCatalogEntry, error) {
	_, entries, err := fetchGenericCatalogUncached(ctx)
	if err != nil {
		return genericCatalogEntry{}, err
	}
	for _, e := range entries {
		if e.PluginID == s.ID && e.PluginVersion == s.Version && !e.Disabled {
			return e, nil
		}
	}
	return genericCatalogEntry{}, ErrManagementInvalid
}
