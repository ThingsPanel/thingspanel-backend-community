"""Reconcile the community host's persistent notification add-ons before cutover."""
import json
import os
from pathlib import Path
import time
import subprocess

PROJECT = 'tp-c-addons'
ALPINE = 'sha256:bc21487101ae47172509130ee1092cc273a831968d64b617776d1f69c81e42ab'
# Official installer config/native/*-publisher.pub, v1.4.8 (raw Ed25519 public keys).
PUBLISHERS = {
    'wecom': '4f6e98429c2d04a003b5d7a9e1826c820049464abb432b57903245f42ca8dc65',
    'aliyunvoice': 'f558daa7fe4046b68b2583b14eba64c4c1dd4ea4cdbdba51ab9846d21c861b90',
}


def write_if_changed(path, contents):
    if path.exists() and path.read_bytes() == contents:
        return
    temp = path.with_suffix(path.suffix + '.next')
    temp.write_bytes(contents)
    os.chmod(temp, 0o600)
    os.replace(temp, path)


def configure_core(core, kit, services):
    env = core['environment']
    hosts = core.setdefault('extra_hosts', [])
    for name, service in services.items():
        if name == 'notification-manager':
            continue
        ip = service['networks']['private']['ipv4_address']
        hosts[:] = [h for h in hosts if not h.startswith((name + ':', name + '='))]
        hosts.append(name + ':' + ip)
        for key, value in [('ORIGINS', 'https://' + name + ':5443'), ('CIDRS', ip + '/32')]:
            field = 'NOTIFICATION_PLUGIN_ALLOWED_' + key
            values = json.loads(env.get(field, '[]'))
            if value not in values:
                values.append(value)
            env[field] = json.dumps(values)
    env.update(NOTIFICATION_INSTALL_SOCKET='/ipc/install.sock', SSL_CERT_FILE='/kit-ca.pem')
    mounts = core.setdefault('volumes', [])
    for source, target in [('ipc', '/ipc'), ('combined.pem', '/kit-ca.pem')]:
        mounts[:] = [m for m in mounts if m.split(':')[1:2] != [target]]
        mounts.append(str(kit / source) + ':' + target + ':ro')


def prepare_addons(runtime, run):
    kit = runtime / 'notify-kit'
    # Existing SMS/DingTalk trust and installation state belong to the host.
    bundle = (kit / 'combined.pem').read_bytes()
    (kit / 'ipc').mkdir(mode=0o700, exist_ok=True)
    template = Path(__file__).with_name('notification_addons.json').read_bytes()
    services = json.loads(template)['services']
    for plugin, public_key in PUBLISHERS.items():
        write_if_changed(kit / (plugin + '-publisher.pub'), bytes.fromhex(public_key))
    for name in services:
        if name == 'notification-manager':
            continue
        pem = kit / (name + '.pem')
        if not pem.exists():
            run(['openssl', 'req', '-x509', '-newkey', 'rsa:2048', '-nodes',
                 '-keyout', name + '.key.next', '-out', name + '.crt.next',
                 '-days', '1825', '-subj', '/CN=' + name,
                 '-addext', 'subjectAltName=DNS:' + name], cwd=kit)
            cert = (kit / (name + '.crt.next')).read_bytes()
            key = kit / (name + '.key.next')
            write_if_changed(pem, cert + key.read_bytes())
            key.unlink()
            (kit / (name + '.crt.next')).unlink()
        run(['openssl', 'x509', '-in', str(pem), '-checkend', '0', '-noout'])
        public = run(['openssl', 'x509', '-in', str(pem)]).encode().strip()
        if public not in bundle:
            bundle = bundle.rstrip() + b'\n' + public + b'\n'
    write_if_changed(kit / 'combined.pem', bundle)
    compose = kit / 'addons.json'
    write_if_changed(compose, template)
    if not run(['docker', 'image', 'ls', '-q', 'alpine:3.21']):
        for registry in ('docker.m.daocloud.io', 'docker.io'):
            source = registry + '/library/alpine@' + ALPINE
            try:
                run(['docker', 'pull', source], timeout=75)
            except (RuntimeError, subprocess.TimeoutExpired):
                continue
            run(['docker', 'tag', source, 'alpine:3.21'])
            break
        else:
            raise RuntimeError('Unable to fetch the notification Alpine runtime')
    args = ['docker', 'compose', '-p', PROJECT, '-f', str(compose)]
    run(args + ['up', '-d', '--pull', 'missing'])
    for attempt in range(20):
        try:
            for socket in ('generic', 'wecom', 'aliyunvoice'):
                if not (kit / 'ipc' / (socket + '.sock')).is_socket():
                    raise RuntimeError('Missing notification installer socket')
            response = run(['curl', '-fsS', '--max-time', '12', '--unix-socket',
                            str(kit / 'ipc/generic.sock'), 'http://localhost/catalog'])
            if not isinstance(json.loads(response).get('items'), list):
                raise RuntimeError('Invalid notification catalog')
            run(['curl', '-sS', '--noproxy', '*', '--max-time', '5', '--cacert',
                 str(kit / 'combined.pem'), '--resolve', 'notification-gateway:5443:' +
                 services['notification-gateway']['networks']['private']['ipv4_address'],
                 '-o', '/dev/null', 'https://notification-gateway:5443/'])
            return services
        except (RuntimeError, ValueError):
            if attempt == 19:
                raise
            time.sleep(2)
