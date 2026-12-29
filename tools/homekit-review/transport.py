#!/usr/bin/env python3
"""Trusted one-shot direct HAP IP transport candidate; private parent pipes only.

The authenticated backend selects and authorizes the target before invocation.
Never accept a public/network request here, never expose the output to a user,
never store pairing data or PINs. There is no standalone HTTP server or retry.
"""
import asyncio
import ipaddress
import json
import pathlib
import re
import sys

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
from hap_client import LightClient, LAN_NETWORKS, validate_pairing
from aiohomekit.characteristic_cache import CharacteristicCacheMemory
from aiohomekit.controller.ip.controller import IpController
from aiohomekit.controller.ip.discovery import IpDiscovery
from aiohomekit.zeroconf import HomeKitService
from aiohomekit.model.categories import Categories
from aiohomekit.model.feature_flags import FeatureFlags
from aiohomekit.model.status_flags import StatusFlags

_ID = re.compile(r"[0-9A-Fa-f]{2}(?::[0-9A-Fa-f]{2}){5}")
_PIN = re.compile(r"[0-9]{3}-[0-9]{2}-[0-9]{3}")

def pairs(p):
    out = {}
    for key, value in p:
        if key in out:
            raise ValueError("duplicated field")
        out[key] = value
    return out

def target(req):
    if type(req) is not dict or req.get("operation") not in {"enroll", "read"}:
        raise ValueError("unsupported operation")
    fields = {"operation", "ip", "port", "accessory_id", "aid", "pin" if req["operation"] == "enroll" else "record"}
    if set(req) != fields:
        raise ValueError("invalid fields")
    if type(req["ip"]) is not str:
        raise ValueError("invalid endpoint")
    ip = ipaddress.IPv4Address(req["ip"])
    if str(ip) != req["ip"] or not any(ip in n for n in LAN_NETWORKS):
        raise ValueError("invalid endpoint")
    if type(req["port"]) is not int or not 1024 <= req["port"] <= 65535:
        raise ValueError("invalid port")
    if type(req["aid"]) is not int or not 1 <= req["aid"] <= 65535:
        raise ValueError("invalid child")
    if type(req["accessory_id"]) is not str or not _ID.fullmatch(req["accessory_id"]):
        raise ValueError("invalid identity")
    if req["operation"] == "enroll" and (type(req["pin"]) is not str or not _PIN.fullmatch(req["pin"])):
        raise ValueError("invalid PIN format")
    return str(ip), req["port"], req["accessory_id"], req["aid"]

async def read(req, record, ip, port, identity, aid):
    client = LightClient(record, [ip], approved_port=port,
                         approved_accessory_id=identity, approved_aid=aid)
    try:
        result = await client.read(aid)
        if not client.pairing.connection.is_secure:
            raise ValueError("secure session unavailable")
        return {**result, "encrypted": True}
    finally:
        await client.close()

async def run(req):
    ip, port, identity, aid = target(req)
    async with asyncio.timeout(25):
        if req["operation"] == "read":
            return await read(req, req["record"], ip, port, identity, aid)
        discovery = IpDiscovery(IpController(CharacteristicCacheMemory(), None),
            HomeKitService(name="approved", id=identity, model="approved", feature_flags=FeatureFlags(0),
                status_flags=StatusFlags.UNPAIRED, config_num=1, state_num=1,
                category=Categories.OTHER, protocol_version="1.0", type="_hap._tcp.local.",
                address=ip, addresses=[ip], port=port))
        paired = None
        try:
            finish = await discovery.async_start_pairing("approved")
            paired = await finish(req["pin"])
            record = dict(paired.pairing_data)
            record.pop("AccessoryIPs", None)
            record = validate_pairing(record, [ip], approved_port=port, approved_accessory_id=identity)
        finally:
            if paired is not None:
                await paired.close()
            await discovery.close()
        # Pair Verify and read the exact authorized child independently, before
        # returning the pairing record to the trusted parent for encryption.
        await read(req, record, ip, port, identity, aid)
        return {"record": record, "verified": True}

def main():
    try:
        raw = sys.stdin.buffer.read(8193)
        if not raw or len(raw) > 8192:
            return 1
        req = json.loads(raw, object_pairs_hook=pairs)
        obj = asyncio.run(run(req))
        sys.stdout.write(json.dumps(obj, separators=(",", ":")))
        return 0
    except Exception:
        # No vendor exception, target, key, or PIN on stdout or stderr.
        return 1

if __name__ == "__main__":
    raise SystemExit(main())
