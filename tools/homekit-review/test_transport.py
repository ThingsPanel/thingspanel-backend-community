import json
import subprocess
import sys
import unittest
from pathlib import Path
from transport import target

class TransportTests(unittest.TestCase):
    def test_strict_target(self):
        base={"operation":"enroll","ip":"192.168.1.5","port":51245,"accessory_id":"AA:BB:CC:DD:EE:FF","aid":2,"pin":"123-45-678"}
        self.assertEqual(target(base),("192.168.1.5",51245,"AA:BB:CC:DD:EE:FF",2))
        for fields in ({"ip":"8.8.8.8"},{"ip":"127.0.0.1"},{"ip":123},{"ip":"192.168.1.005"},{"port":80},{"port":True},{"aid":0},{"aid":True},{"accessory_id":"invalid"},{"pin":"abcd"},{"operation":"write"},{"unknown":"data"}):
            with self.subTest(fields=fields):
                with self.assertRaises((ValueError,TypeError)):
                    target(base|fields)
        worker=Path(__file__).with_name("transport.py")
        for data in (b'{"operation":"read","operation":"enroll"}', b'{"operation":"write"}', b'x'*8193, b'{}'):
            p=subprocess.run([sys.executable,"-I","-B",str(worker)],input=data,capture_output=True,timeout=5)
            self.assertEqual(p.returncode,1)
            self.assertEqual(p.stdout,b"")
            self.assertEqual(p.stderr,b"")

if __name__=="__main__":
    unittest.main()
