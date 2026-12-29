import ipaddress
import os
import socket
import unittest
from zeroconf import IPVersion, ServiceInfo, Zeroconf
from discover import SERVICE, parse_lan, parse_advertisement, browse

def advertisement(ip="192.168.1.9", device="AA:BB:CC:DD:EE:01", port=51245, props=None, name="fixture", addresses=None):
    return ServiceInfo(SERVICE, f"{name}.{SERVICE}", addresses=addresses or [socket.inet_aton(ip)], port=port,
                       properties=props if props is not None else {"id":device,"sf":"1","md":"fixture"},
                       server=f"{name}.local.")

class DiscoveryTest(unittest.TestCase):
    def test_parse(self):
        ip,net=parse_lan("192.168.1.10","192.168.1.0/24")
        self.assertEqual(parse_advertisement(advertisement(),net),
                         {"accessory_id":"AA:BB:CC:DD:EE:01","ip":"192.168.1.9","port":51245,"advertises_unpaired":True,"verified":False})
        for item in (advertisement(ip="8.8.8.8"),advertisement(ip="192.168.2.1"),advertisement(ip="192.168.1.255"),
                     advertisement(port=80),advertisement(device="bad"),advertisement(props={"id":"AA:BB:CC:DD:EE:01","sf":"invalid"}),
                     advertisement(props={"id":"AA:BB:CC:DD:EE:01","ID":"AA:BB:CC:DD:EE:02","sf":"1"}),
                     advertisement(addresses=[socket.inet_aton("192.168.1.9"),socket.inet_aton("192.168.1.8")])):
            self.assertIsNone(parse_advertisement(item,net))
        for i,n in (("8.8.8.8","8.8.8.0/24"),("127.0.0.1","127.0.0.0/24"),("192.168.1.5","10.0.0.0/24"),
                    ("10.0.0.1","10.0.0.0/8"),("192.168.1.0","192.168.1.0/24")):
            with self.assertRaises(ValueError):
                parse_lan(i,n)

    @unittest.skipUnless(os.getenv("TP_HAP_MDNS_DISPOSABLE")=="1" and os.getenv("GITHUB_ACTIONS")=="true","dedicated CI isolated network namespace only")
    def test_real_multicast(self):
        ip,net=parse_lan("192.168.250.251","192.168.250.0/24")
        zc=Zeroconf(interfaces=["192.168.250.250"],ip_version=IPVersion.V4Only)
        # Both addresses are attached solely inside disposable CI namespace.
        real=advertisement(ip="192.168.250.250")
        unrelated=advertisement(ip="192.168.251.9",device="AA:BB:CC:DD:EE:02",name="wrong-lan")
        try:
            zc.register_service(real)
            zc.register_service(unrelated)
            rows,partial=browse(ip,net,4)
            self.assertFalse(partial)
            self.assertEqual(rows,[{"accessory_id":"AA:BB:CC:DD:EE:01","ip":"192.168.250.250","port":51245,"advertises_unpaired":True,"verified":False}])
            print("PASS real isolated multicast _hap._tcp discovery on explicitly selected RFC1918 interface; outside-subnet advertisement omitted; no pairing")
        finally:
            zc.close()

if __name__=="__main__":
    unittest.main()
