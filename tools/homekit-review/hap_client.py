"""Static-IP HAP controller for an explicitly provisioned synthetic/owner pairing.
No discovery, pairing changes, or persistence; caller supplies a secret from a trusted store.
"""
import asyncio
import ipaddress
import re
from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey
from aiohomekit.characteristic_cache import CharacteristicCacheMemory
from aiohomekit.controller.ip.controller import IpController

LIGHT = "00000043-0000-1000-8000-0026BB765291"
ON = "00000025-0000-1000-8000-0026BB765291"
BRIGHTNESS = "00000008-0000-1000-8000-0026BB765291"
LAN_NETWORKS=tuple(ipaddress.ip_network(n) for n in ("10.0.0.0/8","172.16.0.0/12","192.168.0.0/16"))

def validate_pairing(config, allowed, *, approved_port, approved_accessory_id, laboratory=False):
    # The caller must supply all three fields from its current trusted owner
    # target, not obtain port/identity from the candidate credential itself.
    if type(approved_port) is not int or not 1024<=approved_port<=65535:
        raise ValueError("Invalid approved port")
    if not isinstance(approved_accessory_id,str) or not re.fullmatch(r"[0-9A-Fa-f]{2}(:[0-9A-Fa-f]{2}){5}",approved_accessory_id):
        raise ValueError("Invalid approved accessory identifier")
    required={"AccessoryIP","AccessoryPort","AccessoryPairingID","AccessoryLTPK","iOSPairingId","iOSDeviceLTSK","iOSDeviceLTPK","Connection"}
    if set(config)!=required or config["Connection"]!="IP":
        raise ValueError("Invalid static IP pairing fields")
    host=ipaddress.ip_address(config["AccessoryIP"])
    # Match the actual backend netip.IsPrivate IPv4 policy: Python's
    # is_private also admits link-local/documentation/reserved addresses.
    if host.version!=4 or str(host) not in allowed:
        raise ValueError("Address not authorized")
    if not any(host in n for n in LAN_NETWORKS) and not (laboratory and host.is_loopback):
        raise ValueError("Address not authorized")
    if type(config["AccessoryPort"]) is not int or config["AccessoryPort"]!=approved_port:
        raise ValueError("Invalid port")
    if config["AccessoryPairingID"]!=approved_accessory_id:
        raise ValueError("Invalid accessory identifier")
    if not isinstance(config["iOSPairingId"],str) or not re.fullmatch(r"[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}",config["iOSPairingId"]):
        raise ValueError("Invalid controller identifier")
    keys={}
    for key in ["AccessoryLTPK","iOSDeviceLTSK","iOSDeviceLTPK"]:
        if not isinstance(config[key],str) or not re.fullmatch("[a-fA-F0-9]{64}",config[key]):
            raise ValueError("Invalid key")
        keys[key]=bytes.fromhex(config[key])
        if not any(keys[key]): raise ValueError("Invalid key")
    derived=Ed25519PrivateKey.from_private_bytes(keys["iOSDeviceLTSK"]).public_key().public_bytes_raw()
    if derived!=keys["iOSDeviceLTPK"] or derived==keys["AccessoryLTPK"]:
        raise ValueError("Invalid key relation")
    return dict(config)

class LightClient:
    def __init__(self, config, allowed, *, approved_port, approved_accessory_id, approved_aid, laboratory=False):
        # HAP bridges can expose multiple independent child accessories behind
        # one pairing. The trusted binding must also constrain the child AID.
        if type(approved_aid) is not int or not 1<=approved_aid<=65535:
            raise ValueError("Invalid approved aid")
        self._approved_aid=approved_aid
        self._laboratory=laboratory is True
        self.config=validate_pairing(config,allowed,approved_port=approved_port,approved_accessory_id=approved_accessory_id,laboratory=laboratory)
        # Deliberately never start zeroconf discovery; direct IP is fixed by operator.
        self.controller=IpController(CharacteristicCacheMemory(), None)
        self.pairing=self.controller.load_pairing("static",self.config)
        self.lock=asyncio.Lock()
        self.closed=False

    async def close(self):
        async with self.lock:
            if not self.closed:
                self.closed=True
                await self.pairing.close()

    def _check_aid(self, aid):
        if type(aid) is not int or not 1<=aid<=65535:
            raise ValueError("Invalid aid")
        if aid!=self._approved_aid:
            raise PermissionError("Accessory aid not authorized")

    async def _points(self, aid):
        self._check_aid(aid)
        data=await self.pairing.list_accessories_and_characteristics()
        matches=[s for a in data if a["aid"]==aid for s in a["services"] if s["type"].upper()==LIGHT]
        if len(matches)!=1:
            raise ValueError("Exactly one Lightbulb service required")
        pts={}
        for c in matches[0]["characteristics"]:
            key={ON:"on",BRIGHTNESS:"brightness"}.get(c["type"].upper())
            if key and "pr" in c.get("perms",[]):
                if key in pts: raise ValueError("Duplicate characteristic")
                iid=c["iid"]
                if type(iid) is not int or not 1<=iid<=65535 or any(iid==x[0] for x in pts.values()):
                    raise ValueError("Ambiguous characteristic instance")
                pts[key]=(iid,"pw" in c.get("perms",[]))
        if "on" not in pts: raise ValueError("No light power characteristic")
        return pts

    async def _read(self,aid,points):
        payload=await self.pairing.get_characteristics([(aid,iid) for iid,_ in points.values()])
        result={}
        for k,(iid,_) in points.items():
            item=payload.get((aid,iid),{})
            if item.get("status",0)!=0 or "value" not in item: raise RuntimeError("Characteristic read failed")
            val=item["value"]
            if k=="on":
                if type(val) is bool or (type(val) is int and val in (0,1)): val=bool(val)
                else: raise RuntimeError("Invalid power reading")
            elif type(val) is not int or not 0<=val<=100: raise RuntimeError("Invalid brightness")
            result[k]=val
        return result

    async def read(self,aid):
        self._check_aid(aid)
        async with self.lock:
            if self.closed:
                raise RuntimeError("Pairing session closed")
            async with asyncio.timeout(20):
                return await self._read(aid,await self._points(aid))

    async def set_light_for_lab(self,aid,*,field,value):
        # Deliberately unavailable from platform callbacks; local fixture only.
        self._check_aid(aid)
        if not self._laboratory or not ipaddress.ip_address(self.config["AccessoryIP"]).is_loopback:
            raise PermissionError("Control fixture only")
        if (field=="on" and type(value) is bool) or (field=="brightness" and type(value) is int and 0<=value<=100): pass
        else: raise ValueError("Unsupported light command")
        async with self.lock:
            if self.closed:
                raise RuntimeError("Pairing session closed")
            async with asyncio.timeout(20):
                pts=await self._points(aid)
                iid,writable=pts[field]
                if not writable: raise PermissionError("Read-only")
                result=await self.pairing.put_characteristics([(aid,iid,value)])
                if result.get((aid,iid),{}).get("status",0)!=0:
                    raise RuntimeError("Write refused")
                readback=await self._read(aid,pts)
                if readback[field]!=value: raise RuntimeError("Independent readback mismatch")
                return readback
