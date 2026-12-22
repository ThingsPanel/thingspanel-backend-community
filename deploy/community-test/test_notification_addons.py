import json
from pathlib import Path
import socket
import subprocess
import tempfile
import unittest
from unittest.mock import patch

import notification_addons as addons


class AddonTests(unittest.TestCase):
    def test_reconcile_twice(self):
        with tempfile.TemporaryDirectory() as root:
            kit = Path(root) / 'notify-kit'
            ipc = kit / 'ipc'
            ipc.mkdir(parents=True)
            for name in ('generic', 'wecom', 'aliyunvoice'):
                with socket.socket(socket.AF_UNIX) as sock:
                    sock.bind(str(ipc / (name + '.sock')))
            ca = kit / 'combined.pem'
            ca.write_bytes(b'legacy\n')
            core = {'environment': {'NOTIFICATION_PLUGIN_ALLOWED_ORIGINS': '["https://old:5443"]'},
                    'extra_hosts': ['old:172.17.0.1'], 'volumes': ['/old:/old:ro']}
            calls = []

            def run(args, cwd=None, timeout=None):
                if args[0] == 'openssl':
                    return subprocess.check_output(args, cwd=cwd, stderr=subprocess.PIPE).decode().strip()
                calls.append(args)
                if args[0] == 'curl':
                    return '{"items":[]}'
                if args[1] == 'pull' and 'daocloud' in args[2]:
                    raise subprocess.TimeoutExpired(args, timeout)
                return ''

            def deploy():
                services = addons.prepare_addons(Path(root), run)
                addons.configure_core(core, kit, services)
                return json.dumps(core), ca.read_bytes(), [p.read_bytes() for p in sorted(kit.glob('*.pem'))]

            first = deploy()
            self.assertEqual(first, deploy())
            self.assertTrue(first[1].startswith(b'legacy\n'))
            self.assertEqual(first[1].count(b'BEGIN CERTIFICATE'), 3)
            self.assertIn('https://old:5443', first[0])
            self.assertIn('old:172.17.0.1', core['extra_hosts'])
            self.assertIn('/old:/old:ro', core['volumes'])
            self.assertIn(['docker', 'tag', 'docker.io/library/alpine@' + addons.ALPINE,
                           'alpine:3.21'], calls)
            self.assertEqual(core['environment']['NOTIFICATION_INSTALL_SOCKET'], '/ipc/install.sock')
            self.assertIn('https://notification-gateway:5443', first[0])
            for name in addons.PUBLISHERS:
                self.assertEqual((kit / (name + '-publisher.pub')).stat().st_size, 32)
            (ipc / 'generic.sock').unlink()
            with patch.object(addons.time, 'sleep'), self.assertRaisesRegex(RuntimeError, 'socket'):
                deploy()
