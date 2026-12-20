package catalog

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"time"
)

// Pack creates an offline submission. No catalog signing key is needed here.
func Pack(dir string, entry Entry, binaries map[string]string, private ed25519.PrivateKey) error {
	if !entry.Valid() || len(binaries) == 0 || len(private) != ed25519.PrivateKeySize {
		return ErrInvalid
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	r := Release{Entry: entry}
	for platform, path := range binaries {
		exe, err := readFile(path, maxBinary)
		if err != nil {
			return err
		}
		if !matchesPlatform(exe, platform) {
			return ErrInvalid
		}
		var buf bytes.Buffer
		z := zip.NewWriter(&buf)
		f, err := z.Create("plugin")
		if err != nil {
			return err
		}
		if _, err = f.Write(exe); err != nil {
			return err
		}
		if err = z.Close(); err != nil {
			return err
		}
		b := buf.Bytes()
		a := Artifact{Platform: platform, SHA256: Digest(b), BinarySHA256: Digest(exe)}
		if err = atomicWrite(filepath.Join(dir, archiveName(a)), b, 0644); err != nil {
			return err
		}
		r.Artifacts = append(r.Artifacts, a)
	}
	sort.Slice(r.Artifacts, func(i, j int) bool { return r.Artifacts[i].Platform < r.Artifacts[j].Platform })
	signature, err := sign(r, private)
	if err != nil {
		return err
	}
	a := Approved{Publisher: private.Public().(ed25519.PublicKey), Release: signature}
	if _, err = a.Open(); err != nil {
		return err
	}
	raw, err := json.Marshal(a)
	if err != nil {
		return err
	}
	return atomicWrite(filepath.Join(dir, "submission.json"), raw, 0644)
}

// Update is an operator-only action. The publisher pin must come from the
// approval record, never from the submission itself. A single writer owns dir.
func Update(dir, submission, id string, pin []byte, root ed25519.PrivateKey, revoke bool, ttl time.Duration) error {
	if len(root) != ed25519.PrivateKeySize || ttl < time.Minute || ttl > 366*24*time.Hour {
		return ErrInvalid
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	lock := filepath.Join(dir, ".publishing")
	if err := os.Mkdir(lock, 0700); err != nil {
		return err
	}
	defer os.Remove(lock)
	file := filepath.Join(dir, Filename)
	i := Index{Schema: Schema, Releases: []Approved{}}
	b, err := readFile(file, maxIndex)
	if err == nil {
		i, err = parse(b, root.Public().(ed25519.PublicKey))
		if err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if submission != "" {
		raw, err := readFile(filepath.Join(submission, "submission.json"), maxIndex)
		if err != nil {
			return err
		}
		var a Approved
		if decode(raw, &a) != nil || !bytes.Equal(a.Publisher, pin) {
			return fmt.Errorf("publisher not approved")
		}
		r, err := a.Open()
		if err != nil || key(r.Entry) != id {
			return ErrInvalid
		}
		if slices.Contains(i.Revoked, id) {
			return ErrInvalid
		}
		for _, old := range i.Releases {
			previous, err := old.Open()
			if err != nil {
				return err
			}
			if key(previous.Entry) == id {
				return fmt.Errorf("release %q already exists", id)
			}
		}
		for _, artifact := range r.Artifacts {
			name := archiveName(artifact)
			b, err := readFile(filepath.Join(submission, name), maxPackage)
			if err != nil {
				return err
			}
			if _, err = unpack(b, artifact); err != nil {
				return err
			}
			if err = atomicWrite(filepath.Join(dir, name), b, 0644); err != nil {
				return err
			}
		}
		i.Releases = append(i.Releases, a)
	} else if id != "" {
		found := false
		for _, a := range i.Releases {
			r, err := a.Open()
			if err != nil {
				return err
			}
			if key(r.Entry) == id {
				found = true
				if revoke {
					i.Revoked = append(i.Revoked, id)
				} else {
					// Keep the original signed bytes for immutability checks, hide from new installs.
					i.Withdrawn = append(i.Withdrawn, id)
				}
				break
			}
		}
		if !found {
			return ErrUnavailable
		}
	}
	i.Revision++
	i.IssuedAt = time.Now().Unix()
	i.ExpiresAt = i.IssuedAt + int64(ttl/time.Second)
	signed, err := sign(i, root)
	if err != nil {
		return err
	}
	out, err := json.Marshal(signed)
	if err != nil {
		return err
	}
	if _, err = parse(out, root.Public().(ed25519.PublicKey)); err != nil {
		return err
	}
	return atomicWrite(file, out, 0644)
}
