"""CI-only trusted HAP wire fixture. stdin/stdout is the private parent pipe.
No web server except the synthetic accessory, no actual LAN discovery/pairing.
"""
import asyncio,json,sys,tempfile,uuid,os,pathlib
sys.path.insert(0,str(pathlib.Path(__file__).resolve().parent))
from pyhap.accessory_driver import AccessoryDriver
from pyhap.accessory import Accessory,Bridge
from pyhap.const import CATEGORY_LIGHTBULB
from hap_client import LightClient,validate_pairing
from aiohomekit.characteristic_cache import CharacteristicCacheMemory
from aiohomekit.controller.ip.controller import IpController
from aiohomekit.controller.ip.discovery import IpDiscovery
from aiohomekit.zeroconf import HomeKitService
from aiohomekit.model.categories import Categories
from aiohomekit.model.feature_flags import FeatureFlags
from aiohomekit.model.status_flags import StatusFlags

IP="192.168.250.250"
PORT=51245
class Light(Accessory):
    category=CATEGORY_LIGHTBULB

def send(value):
    print(json.dumps(value,separators=(",",":")),flush=True)

async def main():
    assert os.environ.get("TP_HAP_WIRE_FIXTURE")=="1"
    with tempfile.TemporaryDirectory(prefix="hap-wire-fixture-") as tmp:
        d=AccessoryDriver(address=IP,listen_address=IP,port=PORT,persist_file=tmp+"/fixture.state",loop=asyncio.get_running_loop())
        b=Bridge(d,"fixture-bridge")
        for aid,brightness in ((2,42),(3,70)):
            a=Light(d,"fixture-light",aid=aid)
            s=a.add_preload_service("Lightbulb",chars=["Brightness"])
            s.configure_char("On",value=aid==2)
            s.configure_char("Brightness",value=brightness)
            b.add_accessory(a)
        d.add_accessory(b)
        d.safe_mode=True
        d.aio_stop_event=asyncio.Event()
        await d.http_server.async_start(d.loop)
        # No pre-paired client. The simulated owner receives the fixture-only PIN
        # through the private test pipe, never a log or production field.
        send({"accessory_id":d.state.mac,"pin":d.state.pincode.decode()})
        try:
            while line:=await asyncio.to_thread(sys.stdin.buffer.readline,8193):
                if len(line)>8192:break
                try:
                    req=json.loads(line)
                    if req=={"stop":True}:break
                    if req.get("enroll") is True:
                        assert set(req)=={"enroll","pin","ip","port","accessory_id","aid"}
                        assert req["ip"]==IP and req["port"]==PORT and req["accessory_id"]==d.state.mac and req["aid"]==2
                        discovery=IpDiscovery(IpController(CharacteristicCacheMemory(),None),
                          HomeKitService(name="synthetic-bridge",id=d.state.mac,model="fixture",feature_flags=FeatureFlags(0),status_flags=StatusFlags.UNPAIRED,config_num=1,state_num=1,category=Categories.BRIDGE,protocol_version="1.0",type="_hap._tcp.local.",address=IP,addresses=[IP],port=PORT))
                        pair=None
                        try:
                            finish=await discovery.async_start_pairing("fixture")
                            pair=await finish(req["pin"])
                            record=dict(pair.pairing_data);record.pop("AccessoryIPs",None)
                            record=validate_pairing(record,[IP],approved_port=PORT,approved_accessory_id=d.state.mac)
                        finally:
                            if pair is not None:await pair.close()
                            await discovery.close()
                        check=LightClient(record,[IP],approved_port=PORT,approved_accessory_id=d.state.mac,approved_aid=2)
                        try:
                            assert (await check.read(2))=={"on":True,"brightness":42}
                            assert check.pairing.connection.is_secure
                        finally:await check.close()
                        send({"record":record,"verified":True})
                        continue
                    assert set(req)=={"record","ip","port","accessory_id","aid"}
                    assert req["ip"]==IP and req["port"]==PORT and req["accessory_id"]==d.state.mac and req["aid"]==2
                    client=LightClient(req["record"],[IP],approved_port=PORT,approved_accessory_id=d.state.mac,approved_aid=2)
                    try:
                        values=await client.read(2)
                        assert client.pairing.connection.is_secure
                        send({"on":values["on"],"brightness":values["brightness"],"encrypted":True})
                    finally:await client.close()
                except Exception:
                    send({"error":"fixture_read_failed"})
        finally:
            d.aio_stop_event.set();d.http_server.async_stop()
            await asyncio.sleep(.1)
if __name__=="__main__":
    try:asyncio.run(main())
    except Exception:sys.exit(1)
