package servicecredential

import (
	"bytes"
	"crypto/ed25519"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/netip"
	"regexp"
	"strconv"
)

// Exact IP-only upstream aiohomekit pairing shape. This validator must be
// called by an authenticated owner adapter using its authoritative preapproved
// address, accessory identity and port. It never pairs, connects or mints keys.
// It does not accept pairing PINs, unverified URLs, host names, broadcast or
// target settings from runtime JSON. The credential's secret is not logged.
var hapAccessoryID = regexp.MustCompile(`^[A-Fa-f0-9]{2}(:[A-Fa-f0-9]{2}){5}$`)
var hapControllerID = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func ValidateHAPRecord(raw []byte, approvedIP netip.Addr, approvedPort uint16, approvedAccessoryID string) error {
	if len(raw) == 0 || len(raw) > 4096 || !approvedIP.Is4() || !approvedIP.IsPrivate() || approvedIP.IsLoopback() || approvedPort < 1024 || !hapAccessoryID.MatchString(approvedAccessoryID) {
		return ErrDenied
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	value, e := dec.Token()
	if e != nil || value != json.Delim('{') {
		return ErrInvalid
	}
	fields := map[string]string{}
	port := 0
	seen := map[string]bool{}
	for dec.More() {
		k, e := dec.Token()
		name, ok := k.(string)
		if e != nil || !ok || seen[name] {
			return ErrInvalid
		}
		seen[name] = true
		v, e := dec.Token()
		if e != nil {
			return ErrInvalid
		}
		if name == "AccessoryPort" {
			n, ok := v.(json.Number)
			if !ok {
				return ErrInvalid
			}
			port, e = strconv.Atoi(n.String())
			if e != nil || port < 1024 || port > 65535 {
				return ErrInvalid
			}
			continue
		}
		str, ok := v.(string)
		if !ok {
			return ErrInvalid
		}
		switch name {
		case "AccessoryIP", "AccessoryPairingID", "AccessoryLTPK", "iOSPairingId", "iOSDeviceLTSK", "iOSDeviceLTPK", "Connection":
			fields[name] = str
		default:
			return ErrInvalid
		}
	}
	v, e := dec.Token()
	if e != nil || v != json.Delim('}') || dec.Decode(new(any)) != io.EOF || len(seen) != 8 {
		return ErrInvalid
	}
	ip, e := netip.ParseAddr(fields["AccessoryIP"])
	if e != nil || ip != approvedIP || fields["AccessoryPairingID"] != approvedAccessoryID || port != int(approvedPort) || fields["Connection"] != "IP" || !hapControllerID.MatchString(fields["iOSPairingId"]) {
		return ErrDenied
	}
	accessory, e := hex.DecodeString(fields["AccessoryLTPK"])
	if e != nil || len(accessory) != 32 || allZero(accessory) {
		return ErrInvalid
	}
	private, e := hex.DecodeString(fields["iOSDeviceLTSK"])
	if e != nil || len(private) != 32 || allZero(private) {
		return ErrInvalid
	}
	defer func() { clear(private) }()
	pub, e := hex.DecodeString(fields["iOSDeviceLTPK"])
	if e != nil || len(pub) != 32 || allZero(pub) {
		return ErrInvalid
	}
	// aiohomekit stores the Ed25519 seed and corresponding 32-byte public key.
	derived := ed25519.NewKeyFromSeed(private)
	defer func() { clear(derived) }()
	if subtle.ConstantTimeCompare(derived[32:], pub) != 1 || subtle.ConstantTimeCompare(pub, accessory) == 1 {
		return ErrInvalid
	}
	return nil
}
func allZero(v []byte) bool {
	var z byte
	for _, b := range v {
		z |= b
	}
	return z == 0
}
