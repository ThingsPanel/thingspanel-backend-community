package servicecredential

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeHAPFixturePolicy(t *testing.T, path string, s Scope, target HAPTarget) {
	t.Helper()
	b, e := json.Marshal(map[string]any{"targets": []hapOwnerPolicyEntry{{s.TenantID, s.AccessID, target.IP.String(), target.Port, target.AccessoryID, target.AID}}})
	if e != nil || os.WriteFile(path, b, 0600) != nil {
		t.Fatal("fixture policy")
	}
}

func TestHAPOwnerPolicyStrict(t *testing.T) {
	const entry = `{"tenant_id":"tenant-a","access_id":"access-a","ip":"192.168.12.3","port":51239,"accessory_id":"AA:BB:CC:DD:EE:FF","aid":2}`
	wrap := func(s string) []byte { return []byte(`{"targets":[` + s + `]}`) }
	if p, e := parseHAPOwnerPolicy(wrap(entry)); e != nil || p.targets[policyKey("tenant-a", "access-a")].AID != 2 {
		t.Fatal("valid policy denied")
	}
	for name, in := range map[string][]byte{
		"public ip":                            wrap(strings.Replace(entry, "192.168.12.3", "8.8.8.8", 1)),
		"loopback":                             wrap(strings.Replace(entry, "192.168.12.3", "127.0.0.1", 1)),
		"hostname":                             wrap(strings.Replace(entry, "192.168.12.3", "example.local", 1)),
		"ipv6":                                 wrap(strings.Replace(entry, "192.168.12.3", "fd00::1", 1)),
		"invalid port":                         wrap(strings.Replace(entry, "51239", "80", 1)),
		"aid zero":                             wrap(strings.Replace(entry, `"aid":2`, `"aid":0`, 1)),
		"duplicate key":                        wrap(strings.Replace(entry, `"aid":2`, `"aid":2,"aid":3`, 1)),
		"unknown PIN":                          wrap(strings.Replace(entry, `"aid":2`, `"aid":2,"pin":"fixture"`, 1)),
		"duplicate access":                     wrap(entry + "," + strings.Replace(entry, "tenant-a", "tenant-b", 1)),
		"same bridge different owner/endpoint": wrap(entry + "," + strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(entry, "tenant-a", "tenant-b"), "access-a", "access-b"), "192.168.12.3", "192.168.12.4"), "AA:BB:CC:DD:EE:FF", "aa:bb:cc:dd:ee:ff")),
		"same endpoint":                        wrap(entry + "," + strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(entry, "tenant-a", "tenant-b"), "access-a", "access-b"), "AA:BB:CC:DD:EE:FF", "AA:BB:CC:DD:EE:01")),
		"empty":                                wrap(""),
	} {
		t.Run(name, func(t *testing.T) {
			if p, e := parseHAPOwnerPolicy(in); e == nil || p != nil {
				t.Fatal("accepted invalid policy")
			}
		})
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "owner-policy.json")
	if e := os.WriteFile(file, wrap(entry), 0600); e != nil {
		t.Fatal("fixture")
	}
	if _, e := loadHAPOwnerPolicy(file); e != nil {
		t.Fatal("private file rejected")
	}
	if e := os.Chmod(file, 0644); e != nil {
		t.Fatal("fixture chmod")
	}
	if _, e := loadHAPOwnerPolicy(file); e == nil {
		t.Fatal("public permissions accepted")
	}
	if e := os.Chmod(file, 0400); e != nil {
		t.Fatal("fixture chmod")
	}
	link := filepath.Join(dir, "link")
	if e := os.Symlink(file, link); e != nil {
		t.Fatal("fixture link")
	}
	if _, e := loadHAPOwnerPolicy(link); e == nil {
		t.Fatal("symlink accepted")
	}
	if _, e := loadHAPOwnerPolicy("relative"); e == nil {
		t.Fatal("relative path accepted")
	}
}
