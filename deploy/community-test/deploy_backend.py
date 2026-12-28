"""Deploy a verified backend bundle to the community test server (Python 3.6+)."""
from notification_identity import prepare_notification_identity, backend_process_spec, private_json
import fcntl,hashlib,json,os,pathlib,re,shutil,subprocess,sys,tarfile,time,urllib.request

ROOT=pathlib.Path('/opt/tp-community-actions')
APP=pathlib.Path('/home/thingspanel/thingspanel-backend-community')
PM='/root/.local/share/pnpm/pm2'
SHA=sys.argv[1]
if not re.fullmatch('[0-9a-f]{40}',SHA):raise SystemExit('Invalid source revision')
os.umask(0o077);ROOT.mkdir(mode=0o700,exist_ok=True)
# Only the coordinated deployer may switch the community HTTP owner. Reuse its open file
# description so the parent retains the lock across both deployments.
if len(sys.argv)!=3:raise SystemExit('Use the coordinated release entry point')
lock=int(sys.argv[2])
if not os.path.samestat(os.fstat(lock),(ROOT/'deployment.lock').stat()):
 raise SystemExit('Invalid deployment lock')
fcntl.flock(lock,fcntl.LOCK_EX)

def verify_community_owner(target,expected):
 with urllib.request.urlopen('http://127.0.0.1:9999/__encore/healthz',timeout=10) as response:
  if response.status!=200 or json.load(response).get('code')!='ok':
   raise RuntimeError('Community Encore health check failed')
 owners=[p for p in json.loads(subprocess.check_output([PM,'jlist'],timeout=60))
         if p['name']=='thingspanel-backend-community']
 if len(owners)!=1 or owners[0]['pm2_env']['status']!='online':
  raise RuntimeError('Expected one online community owner')
 process=owners[0]
 exe=pathlib.Path('/proc')/str(process['pid'])/'exe'
 if process['pm2_env']['pm_exec_path']!=str(target) or not exe.samefile(target):
  raise RuntimeError('Community executable differs from installed file')
 digest=hashlib.sha256()
 with exe.open('rb') as binary:
  for block in iter(lambda:binary.read(1024*1024),b''):digest.update(block)
 if digest.hexdigest()!=expected:
  raise RuntimeError('Running community executable differs from verified artifact')
 print('Community Encore verified: '+digest.hexdigest(),flush=True)

release=ROOT/'backend-releases'/SHA
if release.exists():
 receipt=release/'result.json'
 manifest_path=release/'manifest.json'
 if receipt.is_file() and manifest_path.is_file():
  result=json.loads(receipt.read_text())
  checksums=json.loads(manifest_path.read_text()).get('sha256',{})
  target=APP/'thingspanel-backend-community'
  running=json.load(urllib.request.urlopen('http://127.0.0.1:9999/api/v1/sys_version',timeout=5))
  if (result.get('commit')==SHA and result.get('status')=='deployed'
      and running.get('data',{}).get('version')=='dev-'+SHA
      and hashlib.sha256(target.read_bytes()).hexdigest()==checksums.get('ThingsPanel-Go')):
   verify_community_owner(target,checksums['ThingsPanel-Go'])
   print(json.dumps({'status':'already-deployed','commit':SHA}));raise SystemExit(0)
 raise SystemExit('Incomplete or changed prior backend release; inspect private failure log')
release.mkdir(parents=True,mode=0o700)

def run(args):
 p=subprocess.run(args,stdout=subprocess.PIPE,stderr=subprocess.STDOUT)
 if p.returncode:
  (release/'failure.private.log').write_bytes(p.stdout)
  raise RuntimeError('Deployment command failed; details retained privately')
 return p.stdout.decode().strip()

package=ROOT/'incoming'/('backend-'+SHA+'.tar.gz')
with tarfile.open(str(package)) as tf:
 for m in tf.getmembers():
  dest=(release/m.name).resolve()
  if m.issym() or m.islnk() or not str(dest).startswith(str(release.resolve())+'/'):raise RuntimeError('Unsafe package entry')
 tf.extractall(str(release))
manifest=json.loads((release/'manifest.json').read_text())
if manifest['commit']!=SHA:raise RuntimeError('Revision mismatch')
if not {'ThingsPanel-Go','configs/community-encore.json'} <= set(manifest['sha256']):
 raise RuntimeError('Community Encore bundle is incomplete')
for name,expected in manifest['sha256'].items():
 p=release/name
 if p.resolve().parent!=release.resolve() and not str(p.resolve()).startswith(str(release.resolve())+'/'):raise RuntimeError('Unsafe checksum path')
 if hashlib.sha256(p.read_bytes()).hexdigest()!=expected:raise RuntimeError('Checksum mismatch: '+name)
binary=release/'ThingsPanel-Go';binary.chmod(0o755)
version='dev-'+SHA
if run(['env','ENCORE_INFRA_CONFIG_PATH='+str(release/'configs/community-encore.json'),str(binary),'--version'])!=version:raise RuntimeError('Build version mismatch')
config=APP/'configs/conf.yml'
if not config.is_file():raise RuntimeError('Existing private runtime configuration required')
config_sha=hashlib.sha256(config.read_bytes()).hexdigest()
# Native ingress startup validates these additive schema changes. Apply the
# verified release SQL before replacing the process, not after startup fails.
import yaml
platform_config=yaml.safe_load(config.read_text())
relational=platform_config.get('relational',{})
if relational.get('driver')=='postgres':
 database=relational.get('postgres',{}).get('platform',{}).get('database')
 if not isinstance(database,str) or not re.fullmatch('[A-Za-z0-9_]+',database):
  raise RuntimeError('Explicit platform database name required for broker upgrade')
 command=['docker','exec','-i','timescaledb','psql','-X','-q','-At','-v','ON_ERROR_STOP=1','-U','postgres','-d',database]
 def broker_sql(body, retry_lock=False):
  for attempt in range(4):
   result=subprocess.run(command+['-v','VERBOSITY=verbose'],input=body.encode(),stdout=subprocess.PIPE,stderr=subprocess.PIPE,timeout=60)
   if result.returncode==0 or not retry_lock or not re.search(rb'ERROR:\s+(40P01|55P03):',result.stderr) or attempt==3:break
   time.sleep(2**attempt)
  if result.returncode:
   (release/'broker-upgrade.failure.private.log').write_bytes(result.stderr)
   raise RuntimeError('Broker schema upgrade failed; existing process was not replaced')
  return result.stdout.decode().strip()
 present=broker_sql("SELECT count(*) FROM information_schema.tables WHERE table_schema='public' AND table_name IN ('broker_connection_observations','broker_telemetry_activity');")
 if present not in ('0','2'):raise RuntimeError('Incomplete broker schema requires repair')
 if present=='2':
  # Each numbered migration is an independently replayable transaction. Avoid
  # holding observation-table locks through unrelated DDL on a busy broker.
  broker_sql("CREATE TABLE IF NOT EXISTS community_broker_deploy_migrations (filename text PRIMARY KEY, sha256 char(64) NOT NULL)")
  for name in ['017_delegated_routes.sql','018_native_runtime_registrations.sql','019_native_runtime_credential_lifecycle.sql','020_native_credential_leases.sql','021_native_runtime_lifecycle.sql','022_native_runtime_configuration.sql','023_automation_effect_dispatch_index.sql','024_broker_children_lookup.sql','025_telemetry_pipeline.sql','026_telemetry_fanout.sql','027_health_backlog.sql','028_plugin_command_executions.sql']:
   migration=release/'sql/broker'/name
   raw=migration.read_bytes()
   digest=hashlib.sha256(raw).hexdigest()
   applied=broker_sql("SELECT sha256 FROM community_broker_deploy_migrations WHERE filename='%s'" % name)
   if applied:
    if applied!=digest:raise RuntimeError('Applied broker migration checksum changed: '+name)
    continue
   statement=raw.decode()
   if name=='017_delegated_routes.sql':
    existing=broker_sql("SELECT count(*) FROM information_schema.columns WHERE table_schema='public' AND table_name IN ('broker_connection_observations','broker_telemetry_activity') AND column_name='delegated_route' AND udt_name='jsonb'")
    if existing=='2':statement=''
   broker_sql("BEGIN; SET LOCAL lock_timeout='4s'; SET LOCAL statement_timeout='30s';\n"+statement+
              "\nINSERT INTO community_broker_deploy_migrations(filename,sha256) VALUES ('%s','%s'); COMMIT;" % (name,digest), retry_lock=True)

target=APP/'thingspanel-backend-community'
shutil.copy2(str(target),str(release/'backend.before'))
resources=['sql','static','configs/community-encore.json','configs/casbin.conf','configs/messages.yaml','configs/messages_str.yaml']
before=release/'resources.before';before.mkdir()
existing=[]
for name in resources:
 p=APP/name;backup=before/name
 if p.exists():
  backup.parent.mkdir(parents=True,exist_ok=True)
  if p.is_dir():shutil.copytree(str(p),str(backup))
  else:shutil.copy2(str(p),str(backup))
  existing.append(name)
def install_file(src,dest):
 dest.parent.mkdir(parents=True,exist_ok=True)
 temp=dest.with_name(dest.name+'.deploy-next');shutil.copy2(str(src),str(temp));os.replace(str(temp),str(dest))
def install_resources(source):
 for name in resources:
  p=source/name
  if p.is_dir():
   for f in p.rglob('*'):
    if f.is_file():install_file(f,APP/name/f.relative_to(p))
  elif p.is_file():install_file(p,APP/name)
def wait_version(expected):
 for _ in range(45):
  try:
   with urllib.request.urlopen('http://127.0.0.1:9999/health',timeout=3) as response:
    if response.status!=200:raise RuntimeError('Health failed')
   with urllib.request.urlopen('http://127.0.0.1:9999/api/v1/sys_version',timeout=3) as response:
    if json.load(response).get('data',{}).get('version')==expected:return
  except Exception:pass
  time.sleep(1)
 raise RuntimeError('Running version did not match deployed source')
old_version=run(['env','ENCORE_INFRA_CONFIG_PATH='+str(APP/'configs/community-encore.json'),str(target),'--version'])
from broker_upgrade import upgrade_broker
runtime=pathlib.Path('/opt/tp-community-main-20261028')
native_env=json.loads((runtime/'compose.encore.private.json').read_text())['services']['encore-api']['environment']
broker_env=upgrade_broker(ROOT, release, SHA, run, native_env)
notification_env=prepare_notification_identity(pathlib.Path('/opt/tp-community-main-20261028'))
notification_env.update(broker_env)
processes=json.loads(run([PM,'jlist']))
process=next(p for p in processes if p['name']=='thingspanel-backend-community')
ecosystem=release/'backend.ecosystem.private.json'
notification_env.update(ENCORE_INFRA_CONFIG_PATH=str(APP/'configs/community-encore.json'), ENCORE_LISTEN_ADDR='0.0.0.0:9999', TP_COMMUNITY_CONFIG_FILE=str(config))
spec=backend_process_spec(process,notification_env)
# The existing private YAML enables every SQL trace. Preserve explicit PM2 overrides.
spec['env'].setdefault('GOTP_RELATIONAL_POSTGRES_PLATFORM_LOG_LEVEL','3')
spec['kill_timeout']=35000
private_json(ecosystem,{'apps':[spec]})
previous_ecosystem=release/'backend-before.ecosystem.private.json'
private_json(previous_ecosystem,{'apps':[backend_process_spec(process,{})]})
try:
 install_resources(release)
 if process['pm2_env'].get('status')!='stopped':
  run([PM,'stop','thingspanel-backend-community'])
 install_file(binary,target)
 run([PM,'delete','thingspanel-backend-community'])
 run([PM,'start',str(ecosystem),'--only','thingspanel-backend-community'])
 wait_version(version)
 verify_community_owner(target,manifest['sha256']['ThingsPanel-Go'])
 if hashlib.sha256(config.read_bytes()).hexdigest()!=config_sha:raise RuntimeError('Private configuration changed')
 run([PM,'save'])
except Exception:
 # A failed start can leave no PM2 entry. Restore the previous owner and its
 # environment even if the new process was never created.
 current=next((p for p in json.loads(run([PM,'jlist'])) if p['name']=='thingspanel-backend-community'),None)
 if current is not None:
  if current['pm2_env']['pm_exec_path']!=str(target):raise RuntimeError('Unexpected community process path')
  run([PM,'delete','thingspanel-backend-community'])
 install_file(release/'backend.before',target);install_resources(before)
 run([PM,'start',str(previous_ecosystem),'--only','thingspanel-backend-community'])
 wait_version(old_version)
 run([PM,'save'])
 (release/'rollback.json').write_text(json.dumps({'restored_version':old_version}));raise
result={'status':'deployed','commit':SHA,'version':version,'previous_version':old_version,'private_config_unchanged':True,'rollback_directory':str(release)}
(release/'result.json').write_text(json.dumps(result,indent=2));print(json.dumps(result))
