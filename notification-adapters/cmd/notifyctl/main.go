// notifyctl separates developer packaging from the signed marketplace release.
package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"encore.app/notification-adapters/catalog"
)

func check(e error) {
	if e != nil {
		log.Fatal(e)
	}
}
func read(path string) []byte { b, e := os.ReadFile(path); check(e); return b }
func writeNew(path string, b []byte, mode os.FileMode) {
	f, e := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	check(e)
	_, e = f.Write(b)
	check(e)
	check(f.Close())
}
func main() {
	log.SetFlags(0)
	if len(os.Args) < 2 {
		log.Fatal("notifyctl keygen | pack | publish | renew | withdraw | revoke | verify")
	}
	op := os.Args[1]
	fs := flag.NewFlagSet(op, flag.ExitOnError)
	key := fs.String("key", "", "private key path (verify: trusted public key)")
	dir := fs.String("dir", "", "output directory (verify: source directory or HTTPS URL)")
	entry := fs.String("entry", "", "entry.json")
	manifest := fs.String("manifest", "", "exact response body of GET /v1/manifest")
	submission := fs.String("submission", "", "publisher submission directory")
	id := fs.String("id", "", "approved plugin.id@x.y.z")
	pin := fs.String("publisher", "", "independently verified publisher public key")
	days := fs.Int("days", 30, "catalog validity, 1-366 days")
	check(fs.Parse(os.Args[2:]))
	if *key == "" {
		log.Fatal("-key required")
	}
	if op == "keygen" {
		pub, priv, e := ed25519.GenerateKey(rand.Reader)
		check(e)
		writeNew(*key, priv, 0600)
		writeNew(*key+".pub", pub, 0644)
		return
	}
	if *dir == "" {
		log.Fatal("-dir required")
	}
	if op == "verify" {
		tmp, err := os.MkdirTemp("", "catalog-check-")
		check(err)
		defer os.RemoveAll(tmp)
		st, err := catalog.New(*dir, *key, tmp)
		check(err)
		entries, err := st.List(context.Background())
		check(err)
		for _, e := range entries {
			_, _, err = st.Fetch(context.Background(), e.PluginID, e.PluginVersion)
			check(err)
			fmt.Println(e.PluginID, e.PluginVersion)
		}
		return
	}
	priv := ed25519.PrivateKey(read(*key))
	if len(priv) != ed25519.PrivateKeySize || !bytes.Equal(ed25519.NewKeyFromSeed(priv.Seed()), priv) {
		log.Fatal("invalid signing key")
	}
	switch op {
	case "pack":
		var e catalog.Entry
		d := json.NewDecoder(bytes.NewReader(read(*entry)))
		d.DisallowUnknownFields()
		check(d.Decode(&e))
		raw := bytes.TrimSpace(read(*manifest))
		check(e.CheckManifest(raw))
		e.ManifestSHA256 = catalog.Digest(raw)
		bins := map[string]string{}
		for _, arg := range fs.Args() {
			k, v, ok := strings.Cut(arg, "=")
			if !ok || v == "" || bins[k] != "" {
				log.Fatal("expected unique platform=executable")
			}
			bins[k] = v
		}
		check(catalog.Pack(*dir, e, bins, priv))
	case "publish", "withdraw", "revoke", "renew":
		if *days < 1 || *days > 366 {
			log.Fatal("invalid validity period")
		}
		var pub []byte
		if op == "publish" {
			if *submission == "" {
				log.Fatal("missing submission")
			}
			pub = read(*pin)
		} else if *submission != "" {
			log.Fatal("unexpected submission")
		}
		if (*id == "") != (op == "renew") {
			log.Fatal("invalid or missing -id")
		}
		check(catalog.Update(filepath.Clean(*dir), *submission, *id, pub, priv, op == "revoke", time.Duration(*days)*24*time.Hour))
	default:
		log.Fatal("unknown command")
	}
}
