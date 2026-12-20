// Package catalog verifies publisher-signed binaries against an independently
// signed, revisioned release index. It never accepts URLs from install requests.
package catalog

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

const Schema = "thingspanel.notification-catalog.v1"
const maxBinary = 48 << 20
const maxPackage = 50 << 20
const maxIndex = 4 << 20

var hostPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]*[.][a-z]{2,63}$`)
var (
	idPattern      = regexp.MustCompile(`^[a-z][a-z0-9_-]*(\.[a-z][a-z0-9_-]*)+$`)
	versionPattern = regexp.MustCompile(`^(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})$`)
	digestPattern  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	ErrInvalid     = errors.New("invalid notification catalog or package")
	ErrUnavailable = errors.New("notification release unavailable")
)

type Entry struct {
	EgressHosts    []string        `json:"egressHosts,omitempty"`
	PluginID       string          `json:"pluginId"`
	PluginVersion  string          `json:"pluginVersion"`
	Name           string          `json:"name"`
	Summary        string          `json:"summary"`
	Channel        string          `json:"channel"`
	ManifestSHA256 string          `json:"manifestSha256"`
	Instructions   []string        `json:"instructions,omitempty"`
	UI             json.RawMessage `json:"ui,omitempty"`
	Disabled       bool            `json:"disabled,omitempty"`
}
type Artifact struct {
	Platform     string `json:"platform"`
	SHA256       string `json:"sha256"`
	BinarySHA256 string `json:"binarySha256"`
}
type Release struct {
	Entry
	Artifacts []Artifact `json:"artifacts"`
}
type Signed struct {
	Payload   []byte `json:"payload"`
	Signature []byte `json:"signature"`
}
type Approved struct {
	Publisher []byte `json:"publisher"`
	Release   Signed `json:"release"`
}
type Index struct {
	Withdrawn []string   `json:"withdrawn,omitempty"`
	Schema    string     `json:"schema"`
	Revision  uint64     `json:"revision"`
	IssuedAt  int64      `json:"issuedAt"`
	ExpiresAt int64      `json:"expiresAt"`
	Releases  []Approved `json:"releases"`
	Revoked   []string   `json:"revoked,omitempty"`
}

func Digest(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }
func Platform() string       { return runtime.GOOS + "-" + runtime.GOARCH }
func key(e Entry) string     { return e.PluginID + "@" + e.PluginVersion }
func (e Entry) Valid() bool {
	if !idPattern.MatchString(e.PluginID) || len(e.PluginID) > 80 || !versionPattern.MatchString(e.PluginVersion) || len(e.Name) > 200 || strings.TrimSpace(e.Name) == "" || !digestPattern.MatchString(e.ManifestSHA256) || e.Disabled {
		return false
	}
	switch e.PluginID {
	case "thingspanel.webhook", "thingspanel.email", "thingspanel.smtp", "thingspanel.unipush", "thingspanel.legacywebhook", "thingspanel.dingtalk", "thingspanel.aliyunsms", "thingspanel.aliyunvoice", "thingspanel.wecom":
		return false
	}
	if _, ok := e.extensions(); !ok {
		return false
	}
	for _, host := range e.EgressHosts {
		if len(host) > 253 || !hostPattern.MatchString(host) || strings.Contains(host, "..") {
			return false
		}
	}
	switch e.Channel {
	case "email", "sms", "voice", "im", "webhook":
		return true
	}
	return false
}
func newer(a, b string) bool {
	x, y := strings.Split(a, "."), strings.Split(b, ".")
	for i, v := range x {
		if v != y[i] {
			u, _ := strconv.Atoi(v)
			w, _ := strconv.Atoi(y[i])
			return u > w
		}
	}
	return false
}
func decode(b []byte, out any) error {
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if d.Decode(out) != nil || d.Decode(new(any)) != io.EOF {
		return ErrInvalid
	}
	return nil
}
func sign(v any, k ed25519.PrivateKey) (Signed, error) {
	b, err := json.Marshal(v)
	if err != nil || len(k) != ed25519.PrivateKeySize {
		return Signed{}, ErrInvalid
	}
	return Signed{b, ed25519.Sign(k, b)}, nil
}
func (s Signed) verify(k []byte, v any) error {
	if len(k) != ed25519.PublicKeySize || !ed25519.Verify(k, s.Payload, s.Signature) {
		return ErrInvalid
	}
	return decode(s.Payload, v)
}
func (a Approved) Open() (Release, error) {
	var r Release
	if a.Release.verify(a.Publisher, &r) != nil || !r.Valid() || len(r.Artifacts) == 0 {
		return Release{}, ErrInvalid
	}
	seen := map[string]bool{}
	for _, f := range r.Artifacts {
		switch f.Platform {
		case "linux-arm64", "linux-amd64", "darwin-arm64":
		default:
			return Release{}, ErrInvalid
		}
		if seen[f.Platform] || !digestPattern.MatchString(f.SHA256) || !digestPattern.MatchString(f.BinarySHA256) {
			return Release{}, ErrInvalid
		}
		seen[f.Platform] = true
	}
	return r, nil
}
func (i Index) entries() (map[string]Release, error) {
	if i.Schema != Schema || i.Revision == 0 || i.ExpiresAt <= i.IssuedAt || i.ExpiresAt-i.IssuedAt > 366*86400 || i.Releases == nil {
		return nil, ErrInvalid
	}
	m := map[string]Release{}
	for _, a := range i.Releases {
		r, err := a.Open()
		if err != nil {
			return nil, err
		}
		k := key(r.Entry)
		if _, ok := m[k]; ok {
			return nil, ErrInvalid
		}
		m[k] = r
	}
	for _, id := range i.Withdrawn {
		delete(m, id)
	}
	for _, id := range i.Revoked {
		delete(m, id)
	}
	return m, nil
}
func (r Release) artifact(platform string) (Artifact, bool) {
	for _, a := range r.Artifacts {
		if a.Platform == platform {
			return a, true
		}
	}
	return Artifact{}, false
}
func compatible(i Index) ([]Entry, error) {
	m, err := i.entries()
	if err != nil {
		return nil, err
	}
	list := make([]Entry, 0, len(m))
	for _, r := range m {
		if _, ok := r.artifact(Platform()); ok {
			list = append(list, r.Entry)
		}
	}
	sort.Slice(list, func(a, b int) bool {
		l, r := list[a], list[b]
		if l.PluginID == r.PluginID {
			return newer(l.PluginVersion, r.PluginVersion)
		}
		return l.PluginID < r.PluginID
	})
	return list, nil
}
func readLimit(r io.Reader, n int64) ([]byte, error) {
	b, e := io.ReadAll(io.LimitReader(r, n+1))
	if e != nil || int64(len(b)) > n {
		return nil, ErrInvalid
	}
	return b, nil
}
func unpack(b []byte, a Artifact) ([]byte, error) {
	if Digest(b) != a.SHA256 {
		return nil, ErrInvalid
	}
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil || len(z.File) != 1 {
		return nil, ErrInvalid
	}
	f := z.File[0]
	if f.Name != "plugin" || !f.Mode().IsRegular() || f.UncompressedSize64 > maxBinary {
		return nil, ErrInvalid
	}
	stream, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer stream.Close()
	exe, err := readLimit(stream, maxBinary)
	if err != nil || !matchesPlatform(exe, a.Platform) || Digest(exe) != a.BinarySHA256 {
		return nil, ErrInvalid
	}
	return exe, nil
}
func parse(b, root []byte) (Index, error) {
	var s Signed
	var i Index
	if len(b) > maxIndex || decode(b, &s) != nil || s.verify(root, &i) != nil || i.IssuedAt > time.Now().Unix()+300 {
		return Index{}, ErrInvalid
	}
	if _, err := i.entries(); err != nil {
		return Index{}, fmt.Errorf("index: %w", err)
	}
	return i, nil
}

// Reject mislabeled packages before starting a container. This bounded
// header check does not replace running the executable during review.
func matchesPlatform(exe []byte, platform string) bool {
	if len(exe) < 64 {
		return false
	}
	if platform == "darwin-arm64" {
		return binary.LittleEndian.Uint32(exe) == 0xfeedfacf && binary.LittleEndian.Uint32(exe[4:]) == 0x0100000c && binary.LittleEndian.Uint32(exe[12:]) == 2
	}
	if !bytes.Equal(exe[:6], []byte{127, 'E', 'L', 'F', 2, 1}) {
		return false
	}
	kind := binary.LittleEndian.Uint16(exe[16:])
	machine := binary.LittleEndian.Uint16(exe[18:])
	return (kind == 2 || kind == 3) && (platform == "linux-arm64" && machine == 183 || platform == "linux-amd64" && machine == 62)
}
