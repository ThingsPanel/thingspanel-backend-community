package servicecredential

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// DiskKeyring is immutable after a successful load. Key material comes only
// from an operator-mounted dedicated secret file, never a customer voucher,
// DB, command line content, or any unrelated service's keyring.
// Do not marshal or log this type. String/GoString are deliberately redacted.
type DiskKeyring struct {
	active int
	keys   map[int][32]byte
}

func (DiskKeyring) String() string               { return "[service credential keyring redacted]" }
func (DiskKeyring) GoString() string             { return "[service credential keyring redacted]" }
func (DiskKeyring) MarshalJSON() ([]byte, error) { return nil, ErrUnavailable }
func (k *DiskKeyring) Current() (int, [32]byte, error) {
	if k == nil {
		return 0, [32]byte{}, ErrUnavailable
	}
	v, e := k.Lookup(k.active)
	return k.active, v, e
}
func (k *DiskKeyring) Lookup(version int) ([32]byte, error) {
	if k == nil || version <= 0 {
		return [32]byte{}, ErrUnavailable
	}
	v, ok := k.keys[version]
	if !ok {
		return [32]byte{}, ErrUnavailable
	}
	return v, nil
}

// LoadDiskKeyring accepts an absolute regular file in a trusted operator
// directory, owner-read-only or owner-read/write. Symlinks, writable-by-other,
// world-readable modes, duplicate/unknown JSON fields and ambiguous versions
// fail closed. Rotation loads a new immutable snapshot after a controlled
// restart; retain every referenced historical key until migration is proven.
// The path must be controlled by the deployment operator, not network requests.
func LoadDiskKeyring(path string) (*DiskKeyring, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, ErrUnavailable
	}
	before, e := os.Lstat(path)
	if e != nil || !before.Mode().IsRegular() || (before.Mode().Perm() != 0400 && before.Mode().Perm() != 0600) {
		return nil, ErrUnavailable
	}
	f, e := os.Open(path)
	if e != nil {
		return nil, ErrUnavailable
	}
	defer f.Close()
	after, e := f.Stat()
	if e != nil || !os.SameFile(before, after) || !after.Mode().IsRegular() || (after.Mode().Perm() != 0400 && after.Mode().Perm() != 0600) {
		return nil, ErrUnavailable
	}
	raw, e := io.ReadAll(io.LimitReader(f, 16385))
	if e != nil || len(raw) > 16384 {
		return nil, ErrUnavailable
	}
	defer func() {
		for i := range raw {
			raw[i] = 0
		}
	}()
	return parseDiskKeyring(raw)
}
func parseDiskKeyring(raw []byte) (*DiskKeyring, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	k := &DiskKeyring{keys: map[int][32]byte{}}
	seen := map[string]bool{}
	keyBytes := map[[32]byte]bool{}
	fail := func() (*DiskKeyring, error) { return nil, ErrUnavailable }
	token, e := d.Token()
	if e != nil || token != json.Delim('{') {
		return fail()
	}
	for d.More() {
		v, e := d.Token()
		if e != nil {
			return fail()
		}
		name, ok := v.(string)
		if !ok || seen[name] {
			return fail()
		}
		seen[name] = true
		switch name {
		case "active_version":
			val, e := d.Token()
			n, ok := val.(json.Number)
			if e != nil || !ok {
				return fail()
			}
			k.active, e = parseVersion(n.String())
			if e != nil {
				return fail()
			}
		case "keys":
			v, e := d.Token()
			if e != nil || v != json.Delim('{') {
				return fail()
			}
			for d.More() {
				name, e := d.Token()
				rawVersion, ok := name.(string)
				if e != nil || !ok {
					return fail()
				}
				version, e := parseVersion(rawVersion)
				if e != nil {
					return fail()
				}
				if _, exists := k.keys[version]; exists || len(k.keys) >= 32 {
					return fail()
				}
				v, e := d.Token()
				encoded, ok := v.(string)
				if e != nil || !ok || len(encoded) != 44 {
					return fail()
				}
				b, e := base64.StdEncoding.Strict().DecodeString(encoded)
				if e != nil || len(b) != 32 || base64.StdEncoding.EncodeToString(b) != encoded {
					return fail()
				}
				var key [32]byte
				copy(key[:], b)
				for i := range b {
					b[i] = 0
				}
				if key == ([32]byte{}) || keyBytes[key] {
					return fail()
				}
				keyBytes[key] = true
				k.keys[version] = key
			}
			end, e := d.Token()
			if e != nil || end != json.Delim('}') {
				return fail()
			}
		default:
			return fail()
		}
	}
	end, e := d.Token()
	if e != nil || end != json.Delim('}') || d.Decode(new(any)) != io.EOF || len(seen) != 2 || len(k.keys) == 0 {
		return fail()
	}
	if _, ok := k.keys[k.active]; !ok {
		return fail()
	}
	for v := range k.keys {
		if v > k.active {
			return fail()
		}
	}
	return k, nil
}
func parseVersion(s string) (int, error) {
	v, e := strconv.ParseInt(s, 10, 32)
	if e != nil || v <= 0 || strings.TrimSpace(s) != s || fmt.Sprint(v) != s {
		return 0, ErrUnavailable
	}
	return int(v), nil
}
