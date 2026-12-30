package servicecredential

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func makeRing(t *testing.T, active int, prior map[int]string) (*DiskKeyring, string, map[int]string) {
	t.Helper()
	keys := map[int]string{}
	for n, k := range prior {
		keys[n] = k
	}
	if _, ok := keys[active]; !ok {
		var b [32]byte
		if _, e := rand.Read(b[:]); e != nil {
			t.Fatal(e)
		}
		keys[active] = base64.StdEncoding.EncodeToString(b[:])
	}
	raw, e := json.Marshal(map[string]any{"active_version": active, "keys": keys})
	if e != nil {
		t.Fatal(e)
	}
	path := filepath.Join(t.TempDir(), "operator-keyring.json")
	if e = os.WriteFile(path, raw, 0400); e != nil {
		t.Fatal(e)
	}
	k, e := LoadDiskKeyring(path)
	if e != nil {
		t.Fatal(e)
	}
	return k, path, keys
}
func TestDiskKeyringFailClosed(t *testing.T) {
	k, p, keys := makeRing(t, 1, nil)
	if v, key, e := k.Current(); e != nil || v != 1 || key == ([32]byte{}) {
		t.Fatal("current key missing")
	}
	if _, e := k.Lookup(2); e == nil {
		t.Fatal("unknown key read")
	}
	if s := fmt.Sprintf("%+v %#v %+v %#v", k, k, *k, *k); strings.Contains(s, keys[1]) || !strings.Contains(s, "redacted") {
		t.Fatal("keyring serialization leaked")
	}
	if _, e := json.Marshal(k); e == nil {
		t.Fatal("keyring JSON allowed")
	}
	for _, mode := range []os.FileMode{0644, 0660, 0200} {
		if e := os.Chmod(p, mode); e != nil {
			t.Fatal(e)
		}
		if _, e := LoadDiskKeyring(p); e == nil {
			t.Fatal("insecure file accepted")
		}
	}
	if e := os.Chmod(p, 0400); e != nil {
		t.Fatal(e)
	}
	sym := filepath.Join(t.TempDir(), "symlink")
	if e := os.Symlink(p, sym); e != nil {
		t.Fatal(e)
	}
	for _, path := range []string{sym, "relative", filepath.Dir(p)} {
		if _, e := LoadDiskKeyring(path); e == nil {
			t.Fatal("unexpected target accepted")
		}
	}
	x := keys[1]
	zero := base64.StdEncoding.EncodeToString(make([]byte, 32))
	bad := []string{
		`{"active_version":1,"active_version":1,"keys":{"1":"` + x + `"}}`, `{"active_version":1,"keys":{"1":"` + x + `","1":"` + x + `"}}`, `{"active_version":1,"keys":{"01":"` + x + `"}}`, `{"active_version":1,"keys":{"1":"` + x + `"},"unexpected":true}`, `{"active_version":1,"keys":{"1":"` + zero + `"}}`, `{"active_version":2,"keys":{"1":"` + x + `"}}`, `{"active_version":1,"keys":{"1":"` + x + `"}}{}`, `{"active_version":1,"keys":{"1":[]}}`, `{"active_version":2,"keys":{"1":"` + x + `","2":"` + x + `"}}`, `{"active_version":1.0,"keys":{"1":"` + x + `"}}`, `{"active_version":1,"keys":{"1":"` + x + `","2":"` + zero + `"}}`,
	}
	for _, v := range bad {
		if _, e := parseDiskKeyring([]byte(v)); e == nil {
			t.Fatal("invalid keyring accepted")
		}
	}
}
func TestDiskKeyringRetainsHistory(t *testing.T) {
	old, _, keys := makeRing(t, 1, nil)
	next, _, _ := makeRing(t, 2, keys)
	box := cipherBox{old}
	v, c, e := box.seal(scope, 1, initial)
	if e != nil || v != 1 {
		t.Fatal("seal old")
	}
	out, e := (cipherBox{next}).open(scope, 1, 1, c)
	if e != nil || string(out) != string(initial) {
		t.Fatal("rotation lost old ciphertext")
	}
	if _, e = (cipherBox{next}).open(scope, 1, 2, c); e == nil {
		t.Fatal("version tamper")
	}
}
