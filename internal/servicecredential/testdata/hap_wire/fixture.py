"""CI-only independent unpaired synthetic accessory. Never a production transport."""
import asyncio,json,sys,tempfile,os
from pyhap.accessory_driver import AccessoryDriver
from pyhap.accessory import Accessory,Bridge
from pyhap.const import CATEGORY_LIGHTBULB

IP="192.168.250.250"
PORT=51245
class Light(Accessory):
    category=CATEGORY_LIGHTBULB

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
        print(json.dumps({"accessory_id":d.state.mac,"pin":d.state.pincode.decode()},separators=(",",":")),flush=True)
        try:
            await asyncio.to_thread(sys.stdin.buffer.readline,8193)
        finally:
            d.aio_stop_event.set();d.http_server.async_stop()
            await asyncio.sleep(.1)
if __name__=="__main__":
    try:asyncio.run(main())
    except Exception:sys.exit(1)
