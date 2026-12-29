#!/usr/bin/env python3
"""Bounded, read-only HomeKit IP mDNS inventory for a trusted LAN operator.

Advertisements are untrusted hints. No Pair Setup, TCP connection, PIN,
credential, auto-approval, or platform configuration is written.
"""
import argparse
import ipaddress
import json
import re
import sys
import threading
import time
from zeroconf import IPVersion, ServiceBrowser, ServiceInfo, ServiceListener, Zeroconf

SERVICE = "_hap._tcp.local."
PRIVATE = tuple(ipaddress.IPv4Network(x) for x in ("10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"))
DEVICE_ID = re.compile(r"^[0-9A-Fa-f]{2}(:[0-9A-Fa-f]{2}){5}$")
MAX_SERVICES = 128

def within_private(network):
    return network.version == 4 and 16 <= network.prefixlen <= 30 and any(network.subnet_of(n) for n in PRIVATE)

def parse_lan(interface, subnet):
    ip, net = ipaddress.IPv4Address(interface), ipaddress.IPv4Network(subnet, strict=True)
    if not within_private(net) or ip not in net or ip in (net.network_address, net.broadcast_address):
        raise ValueError("Select your trusted private LAN interface and /16–/30 IPv4 subnet")
    return ip, net

def parse_advertisement(info, network):
    if info is None or info.type != SERVICE or not 1024 <= info.port <= 65535:
        return None
    props = info.decoded_properties
    # Reject case aliases and invalid advertised state rather than choosing a value.
    if not isinstance(props, dict) or len(props) > 32:
        return None
    lower = {}
    for key, value in props.items():
        if not isinstance(key, str) or key.lower() in lower:
            return None
        lower[key.lower()] = value
    identity, flags = lower.get("id"), lower.get("sf")
    if not isinstance(identity, str) or not DEVICE_ID.fullmatch(identity) or not isinstance(flags, str) or not flags.isascii() or not flags.isdecimal():
        return None
    if len(flags) > 3 or int(flags) > 255:
        return None
    raw = info.ip_addresses_by_version(IPVersion.V4Only)
    # An advertisement pointing outside the selected LAN must never suggest approval.
    if not raw or len(raw) > 8 or any(a not in network or a in (network.network_address, network.broadcast_address) for a in raw):
        return None
    ips = sorted({str(a) for a in raw})
    if len(ips) != 1:
        return None
    return {"accessory_id": identity.upper(), "ip": ips[0], "port": info.port,
            "advertises_unpaired": bool(int(flags) & 1), "verified": False}

class _Listener(ServiceListener):
    def __init__(self):
        self.lock = threading.Lock()
        self.names = set()
        self.overflow = False

    def add_service(self, zc, service_type, name):
        self.update_service(zc, service_type, name)

    def update_service(self, zc, service_type, name):
        if service_type != SERVICE:
            return
        with self.lock:
            if len(self.names) >= MAX_SERVICES and name not in self.names:
                self.overflow = True
            else:
                self.names.add(name)

    def remove_service(self, zc, service_type, name):
        if service_type == SERVICE:
            with self.lock:
                self.names.discard(name)

def browse(interface, network, seconds):
    if not within_private(network) or interface not in network or not 1 <= seconds <= 8:
        raise ValueError("Invalid trusted LAN or timeout")
    listener = _Listener()
    zc = Zeroconf(interfaces=[str(interface)], ip_version=IPVersion.V4Only)
    browser = None
    rows = {}
    ambiguous = set()
    deadline = time.monotonic() + seconds + 2
    try:
        browser = ServiceBrowser(zc, SERVICE, listener=listener)
        time.sleep(seconds)
        with listener.lock:
            names = sorted(listener.names)
            overflow = listener.overflow
        if overflow:
            return [], True
        for name in names:
            remaining = deadline - time.monotonic()
            if remaining <= 0:
                # Do not return potentially incomplete identity collisions.
                return [], True
            info = zc.get_service_info(SERVICE, name, timeout=max(1,min(200,int(remaining*1000))))
            row = parse_advertisement(info, network)
            if not row:
                continue
            key = row["accessory_id"]
            if key in rows and rows[key] != row:
                ambiguous.add(key)
            rows[key] = row
        endpoint_ids = {}
        for key,row in rows.items():
            endpoint = row["ip"],row["port"]
            if endpoint in endpoint_ids:
                ambiguous.update((key,endpoint_ids[endpoint]))
            endpoint_ids[endpoint]=key
        return [rows[k] for k in sorted(rows) if k not in ambiguous], bool(ambiguous)
    finally:
        if browser is not None:
            browser.cancel()
        zc.close()

def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--interface", required=True, help="IPv4 address of your local LAN interface")
    parser.add_argument("--subnet", required=True, help="Selected private IPv4 subnet, e.g. 192.168.1.0/24")
    parser.add_argument("--seconds", type=int, default=4, choices=range(1,9))
    args = parser.parse_args()
    try:
        ip, network = parse_lan(args.interface, args.subnet)
        devices, incomplete = browse(ip, network, args.seconds)
    except (ValueError, OSError):
        print("Discovery unavailable; verify LAN interface/subnet and local multicast access.", file=sys.stderr)
        return 2
    print(json.dumps({"advertisements": devices, "incomplete_or_conflicting": incomplete,
                      "notice":"Unverified hints only. Confirm device label, LAN and ownership; AID after actual pairing. No automatic approval."}, indent=2))
    return int(incomplete)

if __name__ == "__main__":
    raise SystemExit(main())
