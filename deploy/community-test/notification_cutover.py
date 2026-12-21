"""One-time notification upgrade for the coordinated 47 mainline rollout."""
import json
import os
import re
import shutil
import subprocess
import tempfile

from notification_identity import private_json

EXPORT = 'encore-api/cmd/notification-cutover/export.sql'
BINARY = 'notification-cutover'
PM = ['/root/.local/share/pnpm/pm2']
APP = 'thingspanel-backend-community'
PG = ['docker', 'exec', '-i', 'timescaledb']


def query(database, statement, **variables):
    args = PG + ['psql', '-X', '-qAt', '-U', 'postgres', '-d', database, '-v', 'ON_ERROR_STOP=1']
    for key, value in variables.items():
        args.extend(['-v', key + '=' + value])
    data = "BEGIN READ ONLY; SET LOCAL statement_timeout='30s';\n" + statement + '\nROLLBACK;'
    result = subprocess.run(args, input=data.encode(), stdout=subprocess.PIPE, stderr=subprocess.PIPE, timeout=45)
    if result.returncode:
        raise RuntimeError('Notification inventory query failed in ' + database)
    return result.stdout.decode().strip()


def backup(directory, databases):
    size = sum(int(query(db, 'SELECT pg_database_size(current_database());')) for db in databases)
    if shutil.disk_usage(str(directory)).free < size + 384 * 1024**2:
        raise RuntimeError('Insufficient space for notification upgrade backups')
    folder = tempfile.mkdtemp(prefix='notification-before-', dir=str(directory))
    for db in databases:
        with open(os.path.join(folder, db + '.dump'), 'xb') as stream:
            subprocess.run(PG + ['pg_dump', '-U', 'postgres', '-Fc', '-d', db], stdout=stream,
                           stderr=subprocess.PIPE, check=True, timeout=900)
            stream.flush()
            os.fsync(stream.fileno())
        with open(stream.name, 'rb') as stream:
            subprocess.run(PG + ['pg_restore', '--list'], stdin=stream, stdout=subprocess.DEVNULL,
                           stderr=subprocess.PIPE, check=True, timeout=120)
    return folder


def cli_environment(db, environment, deployment):
    password = db['password']
    if isinstance(password, dict):
        password = environment.get(password['$env'])
    if not password:
        raise RuntimeError('Missing private database credential')
    env = dict(PGHOST='127.0.0.1', PGPORT='5432', PGSSLMODE='disable', PGCONNECT_TIMEOUT='5',
               PGUSER=db['username'], PGPASSWORD=password, GOMAXPROCS='1',
               NOTIFICATION_SOURCE_DEPLOYMENT_ID=deployment)
    if db['name'] == 'notification':
        for key in ('NOTIFICATION_KEYRING_B64', 'NOTIFICATION_ACTIVE_KEY_REF'):
            if not environment.get(key):
                raise RuntimeError('Missing notification snapshot keyring')
            env[key] = environment[key]
    return env


SMTP = 'NOTIFICATION_VERIFICATION_SMTP_CONFIG'


def platform_email(database):
    # Old Gin verification used the global EMAIL entry. Never inspect tenant accounts.
    rows = json.loads(query(database, """
        SELECT coalesce(json_agg(config::jsonb), '[]'::json) FROM notification_services_config
        WHERE notice_type='EMAIL' AND status='OPEN';
    """))
    if not rows:
        print('Platform verification email is not configured', flush=True)
        return None
    if len(rows) != 1 or not isinstance(rows[0], dict):
        raise RuntimeError('Expected one enabled platform email configuration')
    account = rows[0]
    fields = ('host', 'port', 'from_email', 'from_password', 'ssl')
    if (not all(isinstance(account.get(key), str) and account[key].strip()
                for key in ('host', 'from_email', 'from_password'))
            or '@' not in account['from_email'] or type(account.get('port')) is not int
            or not 1 <= account['port'] <= 65535 or type(account.get('ssl')) is not bool):
        raise RuntimeError('Invalid platform email configuration')
    # Preserve literal dollars through Compose expansion. Only the plugin decodes the JSON.
    return json.dumps({key: account[key] for key in fields}).replace('$', r'\u0024')


class NotificationCutover:
    def __init__(self, runtime, release, manifest, services, server, platform, coordinated):
        self.release = release
        self.smtp = None
        self.path = runtime / 'notification-cutover.private.json'
        if self.path.is_symlink() or not {EXPORT, BINARY} <= set(manifest['sha256']):
            raise RuntimeError('Missing verified notification upgrade bundle or unsafe receipt')
        if server['host'] not in ('127.0.0.1', '127.0.0.1:5432', 'localhost', 'localhost:5432'):
            raise RuntimeError('Expected local PostgreSQL for community test deployment')
        self.deployment = services['notification-core']['environment']['NOTIFICATION_SOURCE_DEPLOYMENT_ID']
        if not self.deployment or self.deployment != services['encore-api']['environment']['TP_SOURCE_DEPLOYMENT_ID']:
            raise RuntimeError('Mismatched notification deployment')
        databases = server['databases']
        self.db = {spec['name']: name for name, spec in databases.items()
                   if spec['name'] in ('automation', 'notification')}
        self.db['community'] = platform
        if (len(set(self.db.values())) != 3 or
                any(not re.fullmatch('[a-zA-Z0-9_]+', name) for name in self.db.values())):
            raise RuntimeError('Invalid notification upgrade database mapping')
        ids = {name: int(query(name, 'SELECT oid FROM pg_database WHERE datname=current_database();'))
               for name in self.db.values()}
        self.target = {'deployment': self.deployment, 'databases': self.db, 'oids': ids}
        self.state = {'target': self.target, 'phase': 'initial'}
        if self.path.exists():
            self.state = json.loads(self.path.read_text())
            if self.state['target'] != self.target or self.phase not in ('applying', 'converted', 'completed'):
                raise RuntimeError('Notification receipt does not match the active databases')
        if self.phase == 'completed':
            return
        if not coordinated:
            raise RuntimeError('First notification upgrade requires the joint backend and native Action')
        if not services['notification-core']['environment'].get(SMTP):
            self.smtp = platform_email(platform)
        self.export = (release / EXPORT).read_text()
        self.env = {}
        for resource, service in [('automation', 'encore-api'), ('notification', 'notification-core')]:
            name = self.db[resource]
            self.env[name] = cli_environment(databases[name], services[service]['environment'], self.deployment)

    @property
    def phase(self):
        return self.state['phase']

    def record(self, phase, **fields):
        next_state = dict(self.state, phase=phase, **fields)
        private_json(self.path, next_state)
        self.state = next_state

    def command(self, stage, payload, apply=False):
        name = self.db['notification' if stage == 'core' else 'automation']
        args = [str(self.release / BINARY), '-stage', stage, '-tenant', payload['tenant'], '-database', name]
        if apply:
            args.append('-apply')
        result = subprocess.run(args, input=json.dumps(payload).encode(), env=dict(self.env[name], PGDATABASE=name),
                                stdout=subprocess.PIPE, stderr=subprocess.PIPE, timeout=75)
        if result.returncode:
            (self.release / 'notification.failure.private.log').write_bytes(result.stderr)
            raise RuntimeError('Notification ' + stage + ' failed. Inspect the private release log')
        return json.loads(result.stdout.decode())

    def inventory(self):
        for key, statement in [
            ('community', "SELECT count(*) FROM notification_source_outbox WHERE state IN ('pending','retry_wait','leased');"),
            ('automation', "SELECT count(*) FROM auto_outbox WHERE kind='notification' AND state IN ('pending','dispatched');"),
            ('notification', "SELECT count(*) FROM notification_deliveries WHERE dispatch_status IN ('queued','sending') OR delivery_status='pending';"),
        ]:
            if query(self.db[key], statement) != '0':
                raise RuntimeError('Reconcile pending notifications in ' + key + ' before upgrading')
        tenants = query(self.db['community'], """
            SELECT tenant_id FROM notification_source_group_routes WHERE source_deployment_id=:'deployment'
            UNION SELECT tenant_id FROM notification_tenant_default_policies WHERE source_deployment_id=:'deployment'
            UNION SELECT tenant_id FROM notification_groups WHERE notification_type='ENCORE' AND status='OPEN';
            """, deployment=self.deployment).splitlines()
        tenants += query(self.db['automation'], 'SELECT DISTINCT tenant_id FROM auto_rules WHERE deleted_at IS NULL;').splitlines()
        sources = {}
        for tenant in sorted(set(tenants)):
            row = query(self.db['community'], self.export, deployment=self.deployment, tenant=tenant)
            if not row:
                raise RuntimeError('Unverified notification routes, default or pending source events')
            source = json.loads(row)
            if source['tenant'] != tenant or source['deployment'] != self.deployment:
                raise RuntimeError('Notification export identity mismatch')
            sources[tenant] = source
        return sources

    def publications(self):
        rows = query(self.db['notification'], """
            SELECT json_build_array(tenant_id,group_id,version,group_revision,published,event_type)
            FROM notification_policy_publications
            UNION ALL SELECT json_build_array(tenant_id,group_id,version) FROM notification_policy_defaults;
        """)
        result = {}
        for line in rows.splitlines():
            tenant, *row = json.loads(line)
            result.setdefault(tenant, []).append(row)
        return result

    @staticmethod
    def expected(core):
        # The Go manifest omits the empty purpose for unrestricted content.
        rows = [[r['policy'], 1, r['revision'], True, r.get('purpose', '')] for r in core['routes']]
        if core['default']:
            rows.append([core['default'], 1])
        return sorted(rows)

    def prepare(self, sources, folder):
        if self.publications():
            raise RuntimeError('Native policy history exists without an upgrade receipt')
        plans = {}
        for tenant, source in sources.items():
            core = self.command('core', source)
            rules = self.command('rules', core)
            plans[tenant] = {'source': source, 'core': core, 'rules': rules}
        self.record('applying', plans=plans, backup=folder, commit=self.release.name)

    def apply(self):
        plans = self.state['plans']
        if self.inventory() != {key: plan['source'] for key, plan in plans.items()}:
            raise RuntimeError('Notification sources changed after preflight')
        history = self.publications()
        if history.keys() - plans.keys():
            raise RuntimeError('Unexpected native tenant history')
        # Each store commits independently. Recheck the entire plan before resuming.
        pending = []
        for tenant, plan in plans.items():
            core, rules = plan['core'], plan['rules']
            if tenant in history:
                if sorted(history[tenant]) != self.expected(core):
                    raise RuntimeError('Native policies differ from the upgrade plan')
            elif self.command('core', plan['source']) != core:
                raise RuntimeError('Policy readiness changed after preflight')
            current = self.command('rules', core)
            if current not in (rules, dict(rules, revisions=0)):
                raise RuntimeError('Rule revisions differ from the upgrade plan')
            pending.append((tenant, plan, current['revisions']))
        for tenant, plan, revisions in pending:
            core, rules = plan['core'], plan['rules']
            confirmed = dict(core, applied=True)
            if tenant not in history and core['routes']:
                if self.command('core', plan['source'], True) != confirmed:
                    raise RuntimeError('Imported publications differ from preflight')
            if revisions and self.command('rules', confirmed, True) != dict(rules, applied=True):
                raise RuntimeError('Converted rule revisions differ from preflight')
        expected = {t: self.expected(p['core']) for t, p in plans.items() if p['core']['routes']}
        if {t: sorted(rows) for t, rows in self.publications().items()} != expected:
            raise RuntimeError('Publication or default verification failed')
        for plan in plans.values():
            if self.command('rules', plan['core']) != dict(plan['rules'], revisions=0):
                raise RuntimeError('Final rule verification failed')
        self.record('converted')
        print('Notification upgrade verified: {} tenants, {} revisions, {} disabled rules need reselection'.format(
            len(plans), sum(p['rules']['revisions'] for p in plans.values()),
            sum(len(p['rules']['reselect']) for p in plans.values())), flush=True)

    def upgrade(self, run, stop_native, migrate, deploy_backend):
        if self.phase == 'completed':
            deploy_backend()
            migrate()
            return
        stop_native()
        if self.phase == 'initial':
            run(PM + ['stop', APP])
            try:
                sources = self.inventory()
                folder = backup(self.path.parent, list(self.db.values()))
                migrate()
                self.prepare(sources, folder)
            except BaseException:
                if self.phase == 'initial':
                    run(PM + ['restart', APP])
                raise
        else:
            migrate()
        # The new Gin binary cannot write the retired source tables. The other
        # two writers stay stopped until all tenants have been verified.
        deploy_backend()
        if self.phase == 'applying':
            self.apply()

    def configure_email(self, services):
        env = services['notification-core']['environment']
        if self.smtp and not env.get(SMTP):
            env[SMTP] = self.smtp

    def complete(self):
        if self.phase == 'converted':
            self.record('completed', verified_commit=self.release.name)
