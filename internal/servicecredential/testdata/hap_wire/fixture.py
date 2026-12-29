"""CI-only trusted HAP wire fixture. stdin/stdout is the private parent pipe.
No web server except the synthetic accessory, no actual LAN discovery/pairing.
"""
import asyncio,json,sys,tempfile,uuid,os,pathlib
sys.path.insert(0,str(pathlib.Path(__file__).resolve().parent))
from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey
from pyhap.accessory_driver import AccessoryDriver
from pyhap.accessory import Accessory,Bridge
from pyhap.const import CATEGORY_LIGHTBULB
from hap_client import LightClient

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
        key=Ed25519PrivateKey.generate();identity=str(uuid.uuid4())
        d.state.add_paired_client(identity.encode(),key.public_key().public_bytes_raw(),b"\x01")
        record={"AccessoryIP":IP,"AccessoryPort":PORT,"AccessoryPairingID":d.state.mac,"AccessoryLTPK":d.state.public_key.public_bytes_raw().hex(),"iOSPairingId":identity,"iOSDeviceLTSK":key.private_bytes_raw().hex(),"iOSDeviceLTPK":key.public_key().public_bytes_raw().hex(),"Connection":"IP"}
        d.aio_stop_event=asyncio.Event()
        await d.http_server.async_start(d.loop)
        # Registration record travels through inherited private pipe only.
        send({"record":record,"accessory_id":d.state.mac})
        try:
            while line:=await asyncio.to_thread(sys.stdin.buffer.readline,8193):
                if len(line)>8192:break
                try:
                    req=json.loads(line)
                    if req=={"stop":True}:break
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
