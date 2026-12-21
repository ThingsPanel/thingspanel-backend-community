"""Run the real offline conversion for the single, simulated upgrade tenant."""
import json
import os
from pathlib import Path
import subprocess


HERE = Path(__file__).resolve().parent


def check(ok, message):
    if not ok:
        raise RuntimeError(message)


def compose(*args, data=None, env=None):
    return subprocess.run(['docker', 'compose', *args], input=data, text=True, env=env,
                          stdout=subprocess.PIPE, check=True, timeout=100).stdout


def main():
    check(Path.cwd() == HERE / 'upgrade', 'expected the disposable upgrade directory')
    config = json.loads(compose('config', '--format', 'json'))
    check(config['name'] == 'tp-generic-upgrade', 'wrong QA project')
    running = set(compose('ps', '--status', 'running', '--services').split())
    check('postgres' in running and running <= {'postgres', 'redis'}, 'stop application services first')
    tenant = json.loads((HERE / 'upgrade-wecom/private.json').read_text())['tenant_id']
    core = config['services']['notification-core']['environment']
    deployment = core['NOTIFICATION_SOURCE_DEPLOYMENT_ID']
    export = (HERE.parents[1] / 'encore-api/cmd/notification-cutover/export.sql').read_text()
    manifest = json.loads(compose('exec', '-T', 'postgres', 'psql', '-XqAt', '-U', 'postgres',
                                  '-d', 'ThingsPanel', '-v', 'ON_ERROR_STOP=1',
                                  '-v', 'tenant=' + tenant, '-v', 'deployment=' + deployment,
                                  data='BEGIN READ ONLY;\n' + export + '\nROLLBACK;'))
    check(len(manifest['routes']) == 1 and not manifest['default'], 'unexpected QA publication set')

    def stage(name, source, apply=False):
        database = {'core': 'notification', 'rules': 'automation'}[name]
        env = dict(os.environ, PGPASSWORD=core['DB_' + database.upper() + '_PASSWORD'])
        args = ['run', '--rm', '-T', '--no-deps', '--entrypoint', '/qa-cutover',
                '-v', str(HERE / 'cutover') + ':/qa-cutover:ro', '-e', 'PGHOST=postgres',
                '-e', 'PGUSER=postgres', '-e', 'PGDATABASE=' + database, '-e', 'PGPASSWORD',
                '-e', 'PGSSLMODE=disable', 'notification-core', '-stage', name,
                '-database', database, '-tenant', tenant]
        if apply:
            args.append('-apply')
        return json.loads(compose(*args, data=json.dumps(source), env=env))

    checked = stage('core', manifest)
    plan = stage('rules', checked)
    check(plan['revisions'] == 1 and not plan['reselect'], 'expected one convertible pinned rule')
    published = stage('core', manifest, True)
    check(published == dict(checked, applied=True), 'publication changed after preflight')
    check(stage('rules', published, True) == dict(plan, applied=True), 'rule change differed from plan')
    check(stage('rules', published)['revisions'] == 0, 'rule still needs conversion')
    print('Verified one publication and one rule revision before starting the candidate.')


if __name__ == '__main__':
    main()
