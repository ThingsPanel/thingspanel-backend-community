"""Coordinate community backend, Encore and notification deployment on the test host."""
import fcntl
import json
import os
import pathlib
import re
import shutil
import socket
import subprocess
import sys
import tarfile
import time
import urllib.request
import urllib.error
import yaml
from encore_migrations import source_migrations, pending_migrations
from deployment_guard import restore_services_on_failure
from encore_artifacts import validate_prebuilt_image, artifact_sha256, prepare_import_capacity
from notification_identity import prepare_notification_identity, retire_notification_renewal
from notification_addons import prepare_addons, configure_core
from notification_cutover import NotificationCutover

ROOT = pathlib.Path('/opt/tp-community-actions')
RUNTIME = pathlib.Path('/opt/tp-community-main-20261028')
# This constrained test host keeps a bounded reserve in addition to the full
# extraction and double Docker staging budget. Generic helpers default to 1 GiB.
IMPORT_HEADROOM_BYTES = 384 * 1024**2
SHA = sys.argv[1]
if not re.fullmatch('[0-9a-f]{40}', SHA):
    raise SystemExit('Invalid revision')
os.umask(0o077)
lock = (ROOT / 'deployment.lock').open('a')
fcntl.flock(lock, fcntl.LOCK_EX)
release = ROOT / 'encore-releases' / SHA
release.mkdir(parents=True, exist_ok=True)

# Keep rollback releases and images. The build is done in CI, never on the live host.
# Capacity is checked against the verified image below, after approved cache reclaim.
pruned_artifacts=[]
mem = int(next(line.split()[1] for line in pathlib.Path('/proc/meminfo').read_text().splitlines()
               if line.startswith('MemAvailable:')))
if mem < 500 * 1024:
    raise RuntimeError('Insufficient available memory for image import')


def run(args, data=None, cwd=None, env=None, timeout=1800):
    result = subprocess.run(args, input=data, cwd=str(cwd) if cwd else None, env=env,
                            stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=timeout)
    if result.returncode:
        (release / 'failure.private.log').write_bytes(result.stdout)
        raise RuntimeError('Command failed; details retained in private release log')
    return result.stdout.decode().strip()


package = ROOT / 'incoming' / ('encore-' + SHA + '.tar.gz')
with tarfile.open(str(package)) as archive:
    members = archive.getmembers()
    names = [member.name for member in members]
    if len(set(names)) != len(names):
        raise RuntimeError('Duplicate release bundle entries')
    for member in members:
        dest = (release / member.name).resolve()
        if (member.issym() or member.islnk() or not (member.isfile() or member.isdir())
                or not str(dest).startswith(str(release.resolve()) + '/')):
            raise RuntimeError('Unsafe source bundle')
        # Git must see deployment-owned source, not the CI runner's UID.
        member.uid, member.gid = os.getuid(), os.getgid()
        member.uname = member.gname = ''
    manifest = json.load(archive.extractfile('manifest.json'))
    image_manifest = json.load(archive.extractfile('image.json'))
    validate_prebuilt_image(image_manifest,manifest,SHA)
    extracted_bytes = sum(member.size for member in members if member.isfile())
    # Reclaim only the already-approved, reproducible compiler cache. Never
    # prune images, database volumes, release bundles or rollback resources.
    prepare_import_capacity(ROOT, run, extracted_bytes, image_manifest['uncompressed_bytes'],
                            approved_extra_cache=pathlib.Path('/root/.cache/encore-build'),
                            headroom_bytes=IMPORT_HEADROOM_BYTES)
    archive.extractall(str(release), members=members)
manifest = json.loads((release / 'manifest.json').read_text())
if manifest['commit'] != SHA:
    raise RuntimeError('Source revision mismatch')
for name, checksum in manifest['sha256'].items():
    path = release / name
    if not str(path.resolve()).startswith(str(release.resolve()) + '/'):
        raise RuntimeError('Unsafe source manifest')
    if artifact_sha256(path) != checksum:
        raise RuntimeError('Source checksum mismatch')
source = release / 'encore-api'
marketinstall = os.environ.get('TP_DEPLOY_MARKETINSTALL', 'false')
if marketinstall not in ('true', 'false'):
    raise RuntimeError('Invalid TP_DEPLOY_MARKETINSTALL')
image = 'tp-community-encore:source-' + SHA
image_manifest = json.loads((release / 'image.json').read_text())
validate_prebuilt_image(image_manifest,manifest,SHA)
run(['docker','load','-i',str(release / 'image.tar.gz')], timeout=240)
image_id = json.loads(run(['docker', 'image', 'inspect', image]))[0]['Id']
validate_prebuilt_image(image_manifest,manifest,SHA,image_id)

coordinated = sys.argv[2:] == ['--with-backend']
if sys.argv[2:] and not coordinated:
    raise SystemExit('Invalid rollout option')
compose = RUNTIME / 'compose.encore.private.json'
config = json.loads(compose.read_text())
services = ['encore-api', 'notification-core']
for name in services:
    env = config['services'][name].get('environment', {})
    if (env.get('TP_AUTH_MODE') != 'native' or str(env.get('TP_AUTH_PRIVACY_READY')) != '1' or
            not env.get('TP_AUTH_CONFIG_FILE') or not env.get('TP_AUTH_INFRA_SHA256') or
            not env.get('TP_AUTH_INFRA_CONFIG_PATH') or env['TP_AUTH_INFRA_CONFIG_PATH'] != env.get('ENCORE_INFRA_CONFIG_PATH')):
        raise ValueError('Native authentication and privacy configuration required for ' + name)
    filename = 'runtime.encore.private.json' if name == 'encore-api' else 'runtime.notification.private.json'
    if env['TP_AUTH_INFRA_SHA256'] != artifact_sha256(RUNTIME / filename):
        raise ValueError('Native authentication infrastructure checksum mismatch for ' + name)
old_images = {name: config['services'][name]['image'] for name in services}
runtime = json.loads((RUNTIME / 'runtime.encore.private.json').read_text())
databases = runtime['sql_servers'][0]['databases']
resources = {'device_metadata': 'devicemetadata/migrations', 'automation': 'automation/migrations',
             'notification': 'l3-core/notification/migrations', 'file_storage': 'fileassets/migrations',
             'connector_runtime': 'l3-core/connectorcatalog/migrations'}
if marketinstall == 'true':
    resources['market_install'] = 'marketinstall/migrations'
plans = []


def sql(database, script):
    return run(['docker', 'exec', '-i', 'timescaledb', 'psql', '-X', '-U', 'postgres', '-d', database,
                '-At', '-v', 'ON_ERROR_STOP=1'], data=script.encode())


for logical, directory in resources.items():
    matches = [(name, db) for name, db in databases.items() if db['name'] == logical]
    if not matches:
        # Checked before any service is stopped, so the running services are untouched.
        raise RuntimeError('Database ' + logical + ' is not provisioned in runtime.encore.private.json; see ENCORE.md')
    if len(matches) != 1:
        raise RuntimeError('Resource database mapping is ambiguous')
    database, db = matches[0]
    if not re.fullmatch('[a-z0-9_]+', database) or not re.fullmatch('[a-z0-9_]+', db['username']):
        raise RuntimeError('Invalid resource identifier')
    ledger = json.loads(sql(database, 'SELECT coalesce(json_agg(t),\'[]\'::json) FROM deployment_schema_ledger t;'))
    schema = json.loads(sql(database, 'SELECT coalesce(json_agg(t),\'[]\'::json) FROM schema_migrations t;'))
    pending = pending_migrations(source_migrations(source / directory), ledger, schema)
    plans.append((database, db['username'], pending))

compose_args = ['docker', 'compose', '-f', str(compose)]
notification_paths = (
    '/api/v2/notification-groups',
    '/api/v2/notification-policy-publications?nativeGroupId=readiness',
    '/api/v2/notification-default-policy',
)


def wait_healthy(expected):
    for attempt in range(45):
        try:
            for name in services:
                container = run(compose_args + ['ps', '-q', name])
                info = json.loads(run(['docker', 'inspect', container]))[0]
                if not info['State']['Running'] or info['Image'] != expected[name]:
                    raise RuntimeError('Running image mismatch')
            health = json.load(urllib.request.urlopen('http://127.0.0.1:14000/v1/health', timeout=5))
            if health.get('status') != 'ok':
                raise RuntimeError('Encore health failed')
            for path in notification_paths:
                try:
                    with urllib.request.urlopen('http://127.0.0.1:18091' + path, timeout=5):
                        raise RuntimeError('Notification endpoint accepted an unauthenticated request')
                except urllib.error.HTTPError as error:
                    if error.code != 401:
                        raise
            return
        except Exception:
            time.sleep(2)
    raise RuntimeError('Native service verification failed')


def read_tenant_endpoint(request):
    # Only replay acceptance reads. Do not retry a login or an access denial here.
    for attempt in range(3):
        try:
            with urllib.request.urlopen(request, timeout=10) as response:
                if response.status != 200:
                    raise RuntimeError('Acceptance tenant native API failed')
                return json.load(response)
        except (socket.timeout, urllib.error.URLError) as err:
            cause = getattr(err, 'reason', err)
            if not isinstance(cause, socket.timeout) or attempt == 2:
                raise
            print('Acceptance read timed out, retrying '+request.selector, flush=True)
            time.sleep(2 ** attempt)


def verify_tenant_once():
    qa = json.loads((RUNTIME / 'qa-tenant.private.json').read_text())
    request = urllib.request.Request('http://127.0.0.1:14000/api/v1/login',
        data=json.dumps({'email': qa['email'], 'password': qa['password']}).encode(),
        headers={'Content-Type': 'application/json'})
    login = json.load(urllib.request.urlopen(request, timeout=10))
    token = (login.get('data') or {}).get('token')
    if not token:
        raise RuntimeError('Independent acceptance tenant login failed')
    for path in ['/api/v2/thing-models', *notification_paths, '/automation-core/v1/rules?limit=5']:
        request = urllib.request.Request('http://127.0.0.1' + path,
            headers={'Host': 'c.thingspanel.cn', 'Authorization': 'Bearer ' + token, 'x-token': token})
        try:
            result = read_tenant_endpoint(request)
        except urllib.error.HTTPError as err:
            print('Acceptance endpoint {} returned HTTP {}'.format(path,err.code),flush=True)
            raise
        if path in notification_paths and result.get('code') != 200:
            raise RuntimeError('Acceptance tenant notification request failed')


def verify_tenant():
    for attempt in range(3):
        try:
            return verify_tenant_once()
        except urllib.error.HTTPError as err:
            if err.code != 401 or attempt == 2:
                raise
            time.sleep(2 ** attempt)


def deploy_backend():
    if coordinated:
        subprocess.run([sys.executable, str(ROOT / 'incoming/deploy_backend.py'), SHA, str(lock.fileno())],
                       check=True, pass_fds=(lock.fileno(),))
    else:
        prepare_notification_identity(RUNTIME)


def stop_native():
    run(compose_args + ['stop'] + services)


def migrate():
    if cutover.phase == 'completed' and any(pending for _, _, pending in plans):
        stop_native()
    for database, role, pending in plans:
        if not pending:
            continue
        script = 'BEGIN; SET LOCAL ROLE "' + role + '";\n'
        for migration in pending:
            script += migration['sql'] + '\n'
            script += "INSERT INTO deployment_schema_ledger VALUES ({},'{}','{}');\n".format(
                migration['version'], migration['filename'], migration['checksum'])
        script += 'UPDATE schema_migrations SET version={}, dirty=false; COMMIT;'.format(pending[-1]['version'])
        sql(database, script)


app = pathlib.Path('/home/thingspanel/thingspanel-backend-community')
relational = yaml.safe_load((app / 'configs/conf.yml').read_text())['relational']
if relational['driver'] != 'postgres':
    raise RuntimeError('The 47 notification rollout requires the existing PostgreSQL platform')
platform = relational['postgres']['platform']['database']
cutover = NotificationCutover(RUNTIME, release, manifest, config['services'], runtime['sql_servers'][0],
                              platform, coordinated)
normal_rollout = cutover.phase == 'completed'
addons = prepare_addons(RUNTIME, run)
with restore_services_on_failure(compose, services, run,
                                 allow_restore=lambda: normal_rollout or cutover.phase == 'initial'):
    cutover.upgrade(run, stop_native, migrate, deploy_backend)
    config = json.loads(compose.read_text())
    cutover.configure_email(config['services'])
    configure_core(config['services']['notification-core'], RUNTIME / 'notify-kit', addons)
    for name in services:
        config['services'][name]['image'] = image
    temp = compose.with_name('compose.encore.next.private.json')
    temp.write_text(json.dumps(config, indent=2))
    run(['docker', 'compose', '-f', str(temp), 'config', '--quiet'])
    os.replace(str(temp), str(compose))
    run(compose_args + ['up', '-d', '--no-deps'] + services)
    wait_healthy({name: image_id for name in services})
    verify_tenant()

    # Deployment-scoped worker credentials live only in the existing private config.
    # A single systemd oneshot cannot overlap itself, even if one pass is slow.
    scheduler = ROOT / 'automation-scheduler'
    scheduler.mkdir(mode=0o700, exist_ok=True)
    shutil.copyfile(str(ROOT / 'incoming/automation_tick.py'), str(scheduler / 'automation_tick.next.py'))
    os.replace(str(scheduler / 'automation_tick.next.py'), str(scheduler / 'automation_tick.py'))
    pathlib.Path('/etc/systemd/system/tp-automation-tick.service').write_text('''[Unit]
    Description=ThingsPanel native automation scheduler pass
    After=network-online.target docker.service

    [Service]
    Type=oneshot
    ExecStart=/usr/bin/python3 /opt/tp-community-actions/automation-scheduler/automation_tick.py
    TimeoutStartSec=40
    UMask=0077
    ''')
    pathlib.Path('/etc/systemd/system/tp-automation-tick.timer').write_text('''[Unit]
    Description=Wake ThingsPanel native automation every five seconds

    [Timer]
    OnBootSec=10s
    OnUnitInactiveSec=5s
    AccuracySec=1s
    Unit=tp-automation-tick.service

    [Install]
    WantedBy=timers.target
    ''')
    run(['systemctl', 'daemon-reload'])
    run(['systemctl', 'start', 'tp-automation-tick.service'])
    run(['systemctl', 'enable', '--now', 'tp-automation-tick.timer'])
    receipt = json.loads((scheduler / 'last-tick.json').read_text())
    if receipt.get('status') != 'passed':
        raise RuntimeError('Native scheduler acceptance failed')

    retire_notification_renewal(RUNTIME, ROOT, run)
    cutover.complete()

    (release / 'deployment.json').write_text(json.dumps({'commit': SHA, 'image': image, 'image_id': image_id,
        'scheduler': 'tp-automation-tick.timer',
        'notification_identity': 'automatic-scoped-leases',
        'notification_upgrade': cutover.phase,
        'pruned_artifacts':pruned_artifacts,
        'import_headroom_bytes':IMPORT_HEADROOM_BYTES,
        'previous_images': old_images, 'migrations_applied': {database: [m['version'] for m in pending]
                                                           for database, _, pending in plans}}, indent=2))
    print('Encore and notification deployed and verified: ' + SHA)
