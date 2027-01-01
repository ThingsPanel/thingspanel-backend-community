package servicecredential

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
)

var ErrDenied = errors.New("credential authorization denied")
var ErrConflict = errors.New("credential operation conflict")
var ErrUnavailable = errors.New("credential unavailable")
var ErrInvalid = errors.New("invalid credential payload")

// Scope is derived from authoritative access + plugin rows, never caller supplied.
type Scope struct{ TenantID, AccessID, ServicePluginID, ServiceIdentifier, Kind string }

func (s Scope) valid() bool {
	if s.TenantID == "" || s.AccessID == "" || s.ServicePluginID == "" || s.ServiceIdentifier == "" {
		return false
	}
	return (s.Kind == "hap_ip_v1" && s.ServiceIdentifier == "homekit-controller") ||
		(s.Kind == "netatmo_oauth_v1" && s.ServiceIdentifier == "netatmo-weather")
}

// KeyProvider returns externally-managed immutable 256-bit keys; never DB or voucher data.
// Current returns key id; historical versions retained until migration completed.
type KeyProvider interface {
	Current() (int, [32]byte, error)
	Lookup(version int) ([32]byte, error)
}

type cipherBox struct{ keys KeyProvider }

func aad(s Scope, rev int64, version int) []byte {
	// Marshal framed fields to avoid delim collisions.
	b, _ := json.Marshal([]any{"thingspanel/southbound/v1", s.TenantID, s.AccessID, s.ServicePluginID, s.ServiceIdentifier, s.Kind, version, rev})
	return b
}
func aead(key [32]byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}
func (c cipherBox) seal(s Scope, rev int64, body []byte) (int, []byte, error) {
	if c.keys == nil || len(body) == 0 || len(body) > 65536 || !json.Valid(body) {
		return 0, nil, ErrInvalid
	}
	version, key, err := c.keys.Current()
	if err != nil || version <= 0 || key == ([32]byte{}) {
		return 0, nil, ErrUnavailable
	}
	a, err := aead(key)
	if err != nil {
		return 0, nil, ErrUnavailable
	}
	nonce := make([]byte, a.NonceSize())
	if _, err = io.ReadFull(rand.Reader, nonce); err != nil {
		return 0, nil, ErrUnavailable
	}
	return version, a.Seal(nonce, nonce, body, aad(s, rev, version)), nil
}
func (c cipherBox) open(s Scope, rev int64, version int, blob []byte) ([]byte, error) {
	if c.keys == nil || version <= 0 {
		return nil, ErrUnavailable
	}
	key, err := c.keys.Lookup(version)
	if err != nil || key == ([32]byte{}) {
		return nil, ErrUnavailable
	}
	a, err := aead(key)
	if err != nil || len(blob) < a.NonceSize()+a.Overhead() {
		return nil, ErrUnavailable
	}
	plain, err := a.Open(nil, blob[:a.NonceSize()], blob[a.NonceSize():], aad(s, rev, version))
	if err != nil || !json.Valid(plain) {
		return nil, ErrUnavailable
	}
	return plain, nil
}
