package servicecredential

import (
	"context"
	"database/sql"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
)

// Deployment-side review policy; a tenant cannot nominate an arbitrary IP,
// service or bridge. A trusted installer/operator must independently confirm
// the actual accessory and local network before creating this file. It
// contains only target metadata, never PINs, credentials or tokens.
// File changes are read on each resolution so previous authorizations are
// fenced by the existing pre/post enrollment target check.
type hapOwnerPolicyEntry struct {
	TenantID    string `json:"tenant_id"`
	AccessID    string `json:"access_id"`
	IP          string `json:"ip"`
	Port        uint16 `json:"port"`
	AccessoryID string `json:"accessory_id"`
	AID         uint16 `json:"aid"`
}

type hapOwnerPolicy struct {
	targets map[string]HAPTarget
}

func (hapOwnerPolicy) String() string               { return "[private HAP owner policy]" }
func (hapOwnerPolicy) GoString() string             { return "[private HAP owner policy]" }
func (hapOwnerPolicy) MarshalJSON() ([]byte, error) { return nil, ErrDenied }

func parseHAPOwnerPolicy(raw []byte) (*hapOwnerPolicy, error) {
	var config struct {
		Targets []hapOwnerPolicyEntry `json:"targets"`
	}
	if len(raw) == 0 || len(raw) > 65536 || strictJSON(raw, &config) != nil || len(config.Targets) == 0 || len(config.Targets) > 128 {
		return nil, ErrUnavailable
	}
	out := &hapOwnerPolicy{targets: map[string]HAPTarget{}}
	accesses := map[string]bool{}
	accessories := map[string]bool{}
	endpoints := map[netip.AddrPort]bool{}
	for _, item := range config.Targets {
		ip, e := netip.ParseAddr(item.IP)
		target := HAPTarget{ip, item.Port, item.AccessoryID, item.AID}
		endpoint := netip.AddrPortFrom(ip, item.Port)
		id := strings.ToUpper(item.AccessoryID)
		// Pair Setup provisions a bridge-wide credential. Until an explicit
		// shared-key lifecycle is implemented, one initial enrollment per
		// bridge/endpoint is permitted; don't let two tenants pair it.
		if e != nil || ip.String() != item.IP || !target.valid() || !validPolicyID(item.TenantID) || !validPolicyID(item.AccessID) || accesses[item.AccessID] || accessories[id] || endpoints[endpoint] {
			return nil, ErrUnavailable
		}
		accesses[item.AccessID] = true
		accessories[id] = true
		endpoints[endpoint] = true
		out.targets[policyKey(item.TenantID, item.AccessID)] = target
	}
	return out, nil
}

func loadHAPOwnerPolicy(path string) (*hapOwnerPolicy, error) {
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
	raw, e := io.ReadAll(io.LimitReader(f, 65537))
	if e != nil || len(raw) > 65536 {
		return nil, ErrUnavailable
	}
	defer clear(raw)
	return parseHAPOwnerPolicy(raw)
}

// Resolve the current scope from the actual authoritative access/plugin row;
// caller supplies only the access ID after native authentication. Permission
// must be a genuine platform authorization check, never a default allow.
// No public route registration and no port probing.
func newHAPFileOwnerResolver(db *sql.DB, path string, permit func(OwnerPrincipal, string) bool) hapOwnerResolve {
	if db == nil || permit == nil || !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil
	}
	return func(ctx context.Context, owner OwnerPrincipal, access string) (Scope, HAPTarget, error) {
		var s Scope
		if !validPolicyID(access) || !validPolicyID(owner.TenantID) || owner.Delegated || owner.Authority != "TENANT_ADMIN" || !permit(owner, "api/v1/service/access") {
			return s, HAPTarget{}, ErrDenied
		}
		p, e := loadHAPOwnerPolicy(path)
		if e != nil {
			return s, HAPTarget{}, ErrUnavailable
		}
		target, ok := p.targets[policyKey(owner.TenantID, access)]
		if !ok {
			return s, HAPTarget{}, ErrDenied
		}
		s = Scope{TenantID: owner.TenantID, AccessID: access, ServiceIdentifier: "homekit-controller", Kind: "hap_ip_v1"}
		e = db.QueryRowContext(ctx, `SELECT p.id FROM service_access a JOIN service_plugins p ON p.id=a.service_plugin_id
			WHERE a.id=$1 AND a.tenant_id=$2 AND p.service_identifier=$3 AND p.service_type=2`, access, owner.TenantID, s.ServiceIdentifier).Scan(&s.ServicePluginID)
		if e != nil || !s.valid() {
			return Scope{}, HAPTarget{}, ErrDenied
		}
		return s, target, nil
	}
}
