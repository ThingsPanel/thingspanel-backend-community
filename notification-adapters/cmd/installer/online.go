package main

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"
)

var baseURL = "https://r.thingspanel.cn/downloads/notification/dingtalk-robot/1.0.1/"

const chunkSize = 100 * 1024
const maxPackage = 20 << 20

func fetch(ctx context.Context, client *http.Client, url string) ([]byte, error) {
	// The public mirror can close large responses early. Check every range.
	part := func(start, end, total int) ([]byte, int, error) {
		req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
		if err != nil {
			return nil, 0, err
		}
		req.Header.Set("Accept-Encoding", "identity")
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))
		r, e := client.Do(req)
		if e != nil {
			return nil, 0, e
		}
		defer r.Body.Close()
		if r.StatusCode == 200 && start == 0 {
			b, e := io.ReadAll(io.LimitReader(r.Body, maxPackage+1))
			if e != nil || len(b) > maxPackage {
				return nil, 0, errors.New("incomplete release")
			}
			return b, len(b), nil
		}
		var a, z, n int
		_, e = fmt.Sscanf(r.Header.Get("Content-Range"), "bytes %d-%d/%d", &a, &z, &n)
		if e != nil || r.StatusCode != 206 || a != start || n <= start || n > maxPackage || z != min(end, n-1) || (total != 0 && n != total) {
			return nil, 0, errors.New("invalid release range")
		}
		b, e := io.ReadAll(io.LimitReader(r.Body, int64(z-a+2)))
		if e != nil || len(b) != z-a+1 {
			return nil, 0, errors.New("truncated release range")
		}
		return b, n, nil
	}
	first, n, e := part(0, chunkSize-1, 0)
	if e != nil {
		return nil, e
	}
	out := make([]byte, n)
	copy(out, first)
	var wg sync.WaitGroup
	failure := make(chan error, 1)
	sem := make(chan struct{}, 6)
	for off := len(first); off < n; off += chunkSize {
		wg.Add(1)
		go func(start int) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			var err error
			for attempt := 0; attempt < 3; attempt++ {
				if ctx.Err() != nil {
					err = ctx.Err()
					break
				}
				var b []byte
				b, _, err = part(start, min(start+chunkSize, n)-1, n)
				if err == nil {
					copy(out[start:], b)
					return
				}
			}
			select {
			case failure <- err:
			default:
			}
		}(off)
	}
	wg.Wait()
	select {
	case err := <-failure:
		return nil, err
	default:
		return out, nil
	}
}
func (m *manager) packageBytes() ([]byte, error) {
	if _, e := os.Stat(filepath.Join(m.catalog, "release.json")); !os.IsNotExist(e) {
		return m.verified()
	}
	cache := filepath.Join(m.state, "signed-"+selectedRelease.Version)
	cached := manager{catalog: cache, pub: m.pub}
	if _, e := os.Stat(cache); !os.IsNotExist(e) {
		return cached.verified()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 72*time.Second)
	defer cancel()
	client := &http.Client{Timeout: 12 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	url := baseURL + "thingspanel-" + executable + "-" + selectedRelease.Version + "-" + runtime.GOOS + "-" + runtime.GOARCH + ".zip"
	data, e := fetch(ctx, client, url)
	if e != nil {
		return nil, e
	}
	tmp, e := os.MkdirTemp(m.state, ".catalog-")
	if e != nil {
		return nil, e
	}
	defer os.RemoveAll(tmp)
	if e = unpack(data, tmp); e != nil {
		return nil, e
	}
	candidate := manager{catalog: tmp, pub: m.pub}
	b, e := candidate.verified()
	if e != nil {
		return nil, e
	}
	if e = os.Rename(tmp, cache); e != nil {
		return nil, e
	}
	fmt.Printf("verified %s sha256=%s\n", url, checksum(data))
	return b, nil
}
func unpack(data []byte, dir string) error {
	z, e := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if e != nil {
		return e
	}
	limits := map[string]uint64{"release.json": 4096, "release.sig": 64, executable: 32 << 20}
	for _, f := range z.File {
		size, ok := limits[f.Name]
		if !ok || f.UncompressedSize64 > size || !f.Mode().IsRegular() {
			return errors.New("invalid release member")
		}
		delete(limits, f.Name)
		r, e := f.Open()
		if e != nil {
			return e
		}
		b, e := io.ReadAll(io.LimitReader(r, int64(size)+1))
		r.Close()
		if e != nil || uint64(len(b)) > size {
			return errors.New("corrupt release member")
		}
		if e = os.WriteFile(filepath.Join(dir, f.Name), b, 0600); e != nil {
			return e
		}
	}
	if len(limits) != 0 {
		return errors.New("missing release member")
	}
	return nil
}
