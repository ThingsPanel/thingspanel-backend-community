package catalog

import (
	"context"
	"crypto/ed25519"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

const Filename = "catalog.json"

type Store struct {
	mu          sync.Mutex
	base, cache string
	root        []byte
	client      *http.Client
}

func New(baseURL, publicKeyFile, cacheDir string) (*Store, error) {
	root, err := os.ReadFile(publicKeyFile)
	if err != nil || len(root) != ed25519.PublicKeySize || cacheDir == "" {
		return nil, ErrInvalid
	}
	if !filepath.IsAbs(baseURL) {
		u, err := url.Parse(baseURL)
		if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || !(u.Scheme == "https" || u.Scheme == "http" && u.Hostname() == "127.0.0.1") {
			return nil, ErrInvalid
		}
	}
	if err = os.MkdirAll(cacheDir, 0700); err != nil {
		return nil, err
	}
	return &Store{base: strings.TrimRight(baseURL, "/"), cache: cacheDir, root: root, client: &http.Client{Timeout: 50 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}
func readFile(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return readLimit(f, limit)
}
func (s *Store) get(ctx context.Context, name string, limit int64) ([]byte, error) {
	if filepath.IsAbs(s.base) {
		return readFile(filepath.Join(s.base, name), limit)
	}
	req, err := http.NewRequestWithContext(ctx, "GET", s.base+"/"+name, nil)
	if err != nil {
		return nil, err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, ErrUnavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, ErrUnavailable
	}
	return readLimit(resp.Body, limit)
}
func atomicWrite(name string, b []byte, mode os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(name), ".pending-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = f.Chmod(mode); err == nil {
		_, err = f.Write(b)
	}
	if err == nil {
		err = f.Sync()
	}
	if ce := f.Close(); err == nil {
		err = ce
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), name)
}
func (s *Store) index(ctx context.Context) (Index, []byte, error) {
	path := filepath.Join(s.cache, Filename)
	var prev Index
	old, err := readFile(path, maxIndex)
	if err == nil {
		prev, err = parse(old, s.root)
	}
	if err != nil && !os.IsNotExist(err) {
		return Index{}, nil, ErrInvalid
	}
	req, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()
	b, err := s.get(req, Filename, maxIndex)
	if err != nil {
		if !errors.Is(err, ErrInvalid) && prev.ExpiresAt > time.Now().Unix() {
			return prev, old, nil
		}
		return Index{}, nil, err
	}
	i, err := parse(b, s.root)
	if err != nil || i.Revision < prev.Revision || i.Revision == prev.Revision && Digest(b) != Digest(old) || i.ExpiresAt <= time.Now().Unix() {
		return Index{}, nil, ErrInvalid
	}
	if i.Revision != prev.Revision {
		for _, id := range prev.Revoked {
			if !slices.Contains(i.Revoked, id) {
				return Index{}, nil, ErrInvalid
			}
		}
		if err = atomicWrite(path, b, 0600); err != nil {
			return Index{}, nil, err
		}
	}
	return i, b, nil
}
func (s *Store) List(ctx context.Context) ([]Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i, _, err := s.index(ctx)
	if err != nil {
		return nil, err
	}
	return compatible(i)
}
func archiveName(a Artifact) string { return a.SHA256 + ".zip" }
func lookup(i Index, id, version string) (Entry, Artifact, error) {
	m, err := i.entries()
	if err != nil {
		return Entry{}, Artifact{}, err
	}
	r, ok := m[id+"@"+version]
	if !ok || r.PluginID != id || r.PluginVersion != version {
		return Entry{}, Artifact{}, ErrUnavailable
	}
	a, ok := r.artifact(Platform())
	if !ok {
		return Entry{}, Artifact{}, ErrUnavailable
	}
	return r.Entry, a, nil
}
func (s *Store) Fetch(ctx context.Context, id, version string) (Entry, []byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i, index, err := s.index(ctx)
	if err != nil {
		return Entry{}, nil, err
	}
	e, a, err := lookup(i, id, version)
	if err != nil {
		return Entry{}, nil, err
	}
	file := filepath.Join(s.cache, archiveName(a))
	b, err := readFile(file, maxPackage)
	if err != nil || Digest(b) != a.SHA256 {
		b, err = s.get(ctx, archiveName(a), maxPackage)
		if err != nil {
			return Entry{}, nil, err
		}
		if Digest(b) != a.SHA256 {
			return Entry{}, nil, ErrInvalid
		}
		if err = atomicWrite(file, b, 0600); err != nil {
			return Entry{}, nil, err
		}
	}
	exe, err := unpack(b, a)
	if err != nil {
		return Entry{}, nil, err
	}
	snapshot := filepath.Join(s.cache, key(e)+".json")
	if old, err := readFile(snapshot, maxIndex); err == nil {
		prior, err := parse(old, s.root)
		if err != nil {
			return Entry{}, nil, err
		}
		_, oldArtifact, err := lookup(prior, id, version)
		if err != nil || oldArtifact != a {
			return Entry{}, nil, ErrInvalid
		}
	} else if !os.IsNotExist(err) {
		return Entry{}, nil, err
	}
	if err = atomicWrite(snapshot, index, 0600); err != nil {
		return Entry{}, nil, err
	}
	return e, exe, nil
}
func (s *Store) Restore(id, version string) (Entry, []byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !idPattern.MatchString(id) || !versionPattern.MatchString(version) {
		return Entry{}, nil, ErrInvalid
	}
	k := id + "@" + version
	current, err := readFile(filepath.Join(s.cache, Filename), maxIndex)
	if err != nil {
		return Entry{}, nil, err
	}
	latest, err := parse(current, s.root)
	if err != nil || slices.Contains(latest.Revoked, k) {
		return Entry{}, nil, ErrInvalid
	}
	raw, err := readFile(filepath.Join(s.cache, k+".json"), maxIndex)
	if err != nil {
		return Entry{}, nil, err
	}
	prior, err := parse(raw, s.root)
	if err != nil || prior.Revision > latest.Revision {
		return Entry{}, nil, ErrInvalid
	}
	e, a, err := lookup(prior, id, version)
	if err != nil {
		return Entry{}, nil, err
	}
	b, err := readFile(filepath.Join(s.cache, archiveName(a)), maxPackage)
	if err != nil {
		return Entry{}, nil, err
	}
	exe, err := unpack(b, a)
	return e, exe, err
}

// IsRevoked checks only authenticated local revocations. Temporary read failures
// must not remove existing containers; new installs always use index and Fetch.
func (s *Store) IsRevoked(id, version string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := readFile(filepath.Join(s.cache, Filename), maxIndex)
	if err != nil {
		return false
	}
	i, err := parse(b, s.root)
	return err == nil && slices.Contains(i.Revoked, id+"@"+version)
}
