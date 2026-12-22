"""Only for the disposable tp-wecom-formal147 deployment. No implicit mutations."""
import argparse
import datetime as dt
import json
import os
import re
import subprocess
import time
import urllib.error
import urllib.request
import uuid
from pathlib import Path

PROJECT = 'tp-wecom-formal147'
ORIGIN = 'http://127.0.0.1:16516'
AUTO = '/automation-core/v1/'
def require(ok, msg):
    if not ok:
        raise SystemExit(msg)


def docker(*args, data=None):
    return subprocess.run(['docker', *args], input=data, check=True, text=True, stdout=subprocess.PIPE, timeout=100).stdout.strip()


def container(service):
    ids = docker('ps','-q','--filter','label=com.docker.compose.project='+PROJECT,
                 '--filter','label=com.docker.compose.service='+service).splitlines()
    require(len(ids)==1, '未找到唯一运行中的隔离容器 '+service)
    return ids[0]


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *args):
        return None


def api(path, body=None, key=None):
    headers={'Authorization':'Bearer '+token, 'x-token':token, 'Content-Type':'application/json',
             'X-Notification-Binding-Version':'2'}
    if key:
        headers['Idempotency-Key']=stable(key)
    req=urllib.request.Request(ORIGIN+path, headers=headers,
                               data=json.dumps(body).encode() if body is not None else None)
    try:
        with opener.open(req,timeout=35) as response:
            r=json.load(response)
    except urllib.error.HTTPError as err:
        raise SystemExit(f'{path} HTTP {err.code}') from None
    require(r.get('code',200) in (0,200,201), f'{path} 业务码 {r.get("code")}')
    return r


def stable(key):
    return str(uuid.uuid5(uuid.NAMESPACE_OID, PROJECT+'/'+tenant+'/'+key))


def sql(db, statement, write=False):
    require(db in ('ThingsPanel','device_metadata','automation','notification'), '非验收库')
    require(not write or (action=='seed' and db in ('ThingsPanel','device_metadata')), '拒绝写入')
    args=['exec','-i',pg,'psql','-XAtq','-U','postgres','-d',db,'-v','ON_ERROR_STOP=1']
    for k,v in values.items():
        args += ['-v', k+'='+v]
    begin='BEGIN;' if write else 'BEGIN READ ONLY;'
    return docker(*args, data=begin+"\nSET LOCAL lock_timeout='4s';\n"+statement+"\nCOMMIT;\n")


def seed():
    field=dict(kind='TELEMETRY',identifier='level',nameI18n={'default':'水位'},access=dict(read=True,write=False,observe=True),
               valueType=dict(kind='FLOAT',constraint=dict(min=0,max=100,precision=2)),unit='m')
    resources=dict(profile=dict(author='TP',tags=[],cover='',version='1.0',brand='',modelNumber=''),
                   webChartConfig=None,appChartConfig=None)
    model=api('/api/v2/thing-model-commands/create',dict(model=dict(name='水文站水位模型',fields=[field]),resources=resources),'create')
    mid=str(uuid.UUID(model['modelID']))
    api('/api/v2/thing-model-commands/publish',dict(modelID=mid,expectedDraftRevision=model['draftRevision'],
        expectedResourcesRevision=model.get('resourcesRevision',1),changelog='隔离水位告警联调'),'publish')
    snapshot=api('/api/v2/thing-models/'+mid+'/versions/1')
    require(snapshot['model']['fields'][0]['identifier']=='level' and snapshot['publishedRevision']==1,'模型不符')
    values.update(model=mid,snap=str(uuid.UUID(snapshot['snapshotID'])))
    for db,file in [('device_metadata','native.sql'),('ThingsPanel','legacy.sql')]:
        sql(db, Path(__file__).with_name(file).read_text(), True)
    print('水文站模板',values['cfg'],'A',values['a'],'B',values['b'],'模型',mid)


def guard():
    container('automation-scheduler')
    container('notification-wecom')
    require(sql('notification',"""SELECT count(*)=1 AND bool_and(coalesce(
      p.plugin_id='thingspanel.wecom' AND p.origin='https://notification-wecom:5443'
      AND c.channel='im' AND c.config='{"mock_mode":true}'::jsonb,false))
      FROM notification_instances i JOIN notification_instance_configs c
      ON (c.tenant_id,c.instance_id,c.config_version)=(i.tenant_id,i.id,i.current_config_version)
      JOIN notification_plugin_registrations p ON p.id=c.plugin_registration_id
      WHERE i.tenant_id=:'tenant' AND i.enabled;""")=='t','仅允许本租户启用单个企业微信群模拟账号')
    current=api(AUTO+'rules?limit=100').get('rules') or []
    active=[r for r in current if r['enabled']]
    require(all(r['tenant_id']==tenant for r in active), '存在其他租户规则')
    policies=[r for r in active if r['definition']['kind']=='alarm_policy']
    require(len(policies)==1 and not policies[0]['definition'].get('steps'), '应仅有一个无动作的告警配置')
    policy=policies[0]
    spec=policy['definition']['alarm']
    if PROJECT=='tp-generic-upgrade' and spec['sources']==['detector']:
        require(len(active)==1, '升级前应仅有一个旧告警')
        d=policy['definition']
    else:
        links=[r for r in active if r['definition']['kind']=='automation']
        require(len(active)==2 and len(links)==1 and spec['sources']==['event'] and
                spec['allowed_sources']==['automation'], '应仅有一个告警及关联自动化')
        d=links[0]['definition']
        steps=d['steps']
        require(len(steps)==1 and steps[0]['kind']=='alarm' and steps[0]['alarm_policy_id']==policy['id']
                and steps[0]['device_ref']=='target' and steps[0]['value']=='qualified', '只允许触发本次告警')
    require(d.get('recovery') and d['trigger_scope'].get('device_ids')==[values['a']] and
            d['targets'].get('device_ids')==[values['a']], '仅允许一号站单设备可恢复告警')
    print('模拟环境、单个账号及告警确认', active[0]['name'], flush=True)


def trigger():
    guard()
    active=sql('automation',"SELECT count(*) FROM alarm_episodes WHERE tenant_id=:'tenant' AND subject_id=:'a' AND state!='cleared';")
    require(active==('0' if action=='rise' else '1'),'告警状态与操作不符')
    values['start']=sql('automation','SELECT now();')
    print('复查起点',values['start'],flush=True)
    for i,v in enumerate(['3','6'] if action=='rise' else ['4']):
        event=dict(event_id='wecomqa-'+run+'-'+action+'-'+str(i),device_id=values['a'],signal='telemetry',key='level',
                   value=v,unit='m',observed_at=dt.datetime.now(dt.timezone.utc).isoformat())
        first=api(AUTO+'ingress/events',event)
        replay=api(AUTO+'ingress/events',event)
        require(not first['duplicate'] and replay['duplicate'],'重复判定异常或本轮编号已用')
        print('一号站',v,'重放已判重',flush=True)
        time.sleep(2)
    for _ in range(35):
        states=sql('automation',"SELECT state FROM alarm_episodes WHERE tenant_id=:'tenant' AND subject_id=:'a' ORDER BY opened_at DESC LIMIT 1;")
        counts=sql('notification',"""SELECT count(distinct r.id),count(d.id),count(*) FILTER(WHERE d.dispatch_status='accepted' AND d.attempt_count=1)
            FROM notification_requests r LEFT JOIN notification_deliveries d ON d.request_id=r.id AND d.tenant_id=r.tenant_id
            WHERE r.tenant_id=:'tenant' AND r.source_type='alarm' AND r.created_at>=:'start'::timestamptz;""")
        if counts=='1|1|1':
            break
        time.sleep(1)
    print('告警状态',states,'请求、投递、一次受理',counts)
    require(states and (states=='cleared')==(action=='clear') and counts=='1|1|1','请检查告警及通知投递')


if __name__=='__main__':
    p=argparse.ArgumentParser()
    p.add_argument('action',choices=['seed','guard','rise','clear'])
    p.add_argument('--run',default=str(uuid.uuid4()))
    args=p.parse_args()
    action,run=args.action,args.run
    require(re.fullmatch('[a-zA-Z0-9-]{1,40}',run),'无效轮次')
    tenant=os.environ['TP_FIXTURE_TENANT']
    token=os.environ['TP_FIXTURE_TOKEN']
    require(re.fullmatch('[a-zA-Z0-9_-]{1,64}',tenant) and token,'缺测试租户或登录令牌')
    front=container('frontend')
    require('127.0.0.1:16516' in docker('port',front,'8080/tcp').splitlines(),'前端端口不符')
    pg=container('postgres')
    opener=urllib.request.build_opener(urllib.request.ProxyHandler({}),NoRedirect())
    who=api('/api/v1/auth/session-status')['data']
    require(who['tenant_id']==tenant and who['authority']=='TENANT_ADMIN','仅限指定租户管理员')
    try:
        native=str(uuid.UUID(tenant))
    except ValueError:
        native=str(uuid.uuid5(uuid.NAMESPACE_OID,'thingspanel/community/tenant/'+tenant))
    values={k:stable(k) for k in ('cfg','a','b','provider')}
    values.update(tenant=tenant,native=native,prefix='WECOM147-'+stable('prefix')[:8])
    {'seed':seed,'guard':guard,'rise':trigger,'clear':trigger}[action]()
