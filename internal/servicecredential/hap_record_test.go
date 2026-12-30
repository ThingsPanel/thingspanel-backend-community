package servicecredential

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/netip"
	"strings"
	"testing"
)

func TestValidateOwnerAuthorizedHAPRecord(t *testing.T) {
	ap, _, e := ed25519.GenerateKey(rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	pub, key, e := ed25519.GenerateKey(rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	addr := netip.MustParseAddr("192.168.12.3")
	const accessory = "AA:BB:CC:DD:EE:FF"
	rec := map[string]any{"AccessoryIP": addr.String(), "AccessoryPort": 51239, "AccessoryPairingID": accessory, "AccessoryLTPK": hex.EncodeToString(ap), "iOSPairingId": "e82fc6d5-50e0-4a84-b3e7-8a1470092f41", "iOSDeviceLTSK": hex.EncodeToString(key.Seed()), "iOSDeviceLTPK": hex.EncodeToString(pub), "Connection": "IP"}
	raw, _ := json.Marshal(rec)
	if e = ValidateHAPRecord(raw, addr, 51239, accessory); e != nil {
		t.Fatal(e)
	}
	for _, v := range []struct {
		ip   netip.Addr
		port uint16
		id   string
	}{{netip.MustParseAddr("192.168.12.4"), 51239, accessory}, {netip.MustParseAddr("127.0.0.1"), 51239, accessory}, {addr, 51240, accessory}, {addr, 51239, "00:BB:CC:DD:EE:FF"}} {
		if ValidateHAPRecord(raw, v.ip, v.port, v.id) == nil {
			t.Fatal("foreign approved target accepted")
		}
	}
	for _, change := range []struct {
		k string
		v any
	}{{"AccessoryIP", "8.8.8.8"}, {"AccessoryPort", 1023}, {"AccessoryPort", 51239.5}, {"AccessoryLTPK", strings.Repeat("0", 64)}, {"iOSDeviceLTPK", hex.EncodeToString(ap)}, {"iOSPairingId", "not-uuid"}, {"Connection", "BLE"}, {"PIN", "123-45-678"}} {
		r := map[string]any{}
		for k, v := range rec {
			r[k] = v
		}
		r[change.k] = change.v
		b, _ := json.Marshal(r)
		if ValidateHAPRecord(b, addr, 51239, accessory) == nil {
			t.Fatal("invalid record accepted")
		}
	}
	duplicated := append([]byte{}, raw[:len(raw)-1]...)
	duplicated = append(duplicated, []byte(`,"AccessoryIP":"192.168.12.3"}`)...)
	if ValidateHAPRecord(duplicated, addr, 51239, accessory) == nil {
		t.Fatal("duplicate JSON field accepted")
	}
	t.Log("PASS HAP static target, strict record, independently verified Ed25519 seed/public pair and cross-target denial")
}
