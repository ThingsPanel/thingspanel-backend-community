import json,secrets,subprocess,time,os
from pathlib import Path
import requests
here=Path(__file__).parent
state=here/'private.json'
if not state.exists():
 state.touch(mode=0o600)
 state.write_text(json.dumps(dict(password='Az!4'+secrets.token_hex(10),admin='wecom-platform@example.invalid',tenant='wecom-tenant@example.invalid')))
s=json.loads(state.read_text());r=requests.Session();r.trust_env=False
base=os.environ.get('TP_QA_ORIGIN','http://127.0.0.1:16516')
def save():state.write_text(json.dumps(s))
def api(method,path,body=None,token=None,key=None,status=(200,201)):
 h={'Authorization':'Bearer '+token,'x-token':token} if token else {}
 if key:h['Idempotency-Key']=key
 resp=r.request(method,base+path,json=body,headers=h,timeout=100,allow_redirects=False)
 if resp.status_code not in status:raise RuntimeError(f'{method} {path} HTTP {resp.status_code}: '+resp.text[:250])
 obj=resp.json()
 if obj.get('code',200) not in (0,200,201):raise RuntimeError(f'{method} {path} code '+str(obj.get('code'))+': '+str(obj.get('message',obj.get('msg'))))
 return obj.get('data',obj)
for _ in range(80):
 try:
  setup=api('GET','/api/v1/tenant/setup-state');break
 except (requests.RequestException,RuntimeError):time.sleep(2)
else:raise RuntimeError('isolated frontend not ready')
if 'admin_token' not in s:
 api('POST','/api/v1/tenant/super-admin/init',dict(email=s['admin'],password=s['password'],confirm_password=s['password']))
 s['admin_token']=api('POST','/api/v1/login',dict(email=s['admin'],password=s['password']))['token'];save()
 print('fresh isolated administrator initialized')
if 'tenant_token' not in s:
 api('POST','/api/v1/user',dict(email=s['tenant'],password=s['password'],name='企业微信水位模拟',phone_number='13800000000'),s['admin_token'])
 s['tenant_token']=api('POST','/api/v1/login',dict(email=s['tenant'],password=s['password']))['token']
 s['tenant_id']=api('GET','/api/v1/auth/session-status',token=s['tenant_token'])['tenant_id'];save()
 print('fresh isolated tenant initialized')
if os.environ.get('TP_QA_ONLY_IDENTITIES')=='1':
 print('fresh identities ready for UI installation');raise SystemExit(0)
if os.environ.get('TP_QA_UI_ACCOUNT_READY')!='1':
 raise SystemExit('Stop: use the real browser to install, grant and save the mock account first')
rows=api('GET','/api/v2/notification-plugins',token=s['admin_token'])['items']
selected=[p for p in rows if p['pluginId']=='thingspanel.wecom' and p['pluginVersion']=='1.0.0']
assert len(selected)==1
s['plugin_id']=selected[0]['id'];save()
accounts='/api/v2/platform/notification-tenants/'+s['tenant_id']+'/notification-instances'
items=api('GET',accounts,token=s['admin_token'])['items']
selected=[i for i in items if i['pluginRegistrationId']==s['plugin_id'] and i['name']=='147正式镜像企业微信模拟群']
assert len(selected)==1, 'expected exactly one browser-created mock account'
instance=api('GET',accounts+'/'+selected[0]['id'],token=s['admin_token'])
assert instance['enabled'] is True and instance['channel']=='im' and instance['config']=={'mock_mode':True}, 'browser-created account must be enabled and strictly simulation-only'
s['instance_id']=instance['id'];save()
print('browser-created mock account and registration confirmed by read-only API')
