#!/usr/bin/env python3
from lab_api import *
import subprocess, math, re, hashlib, uuid
LABEL='T001'
FAKE_MARKET_ID='11111111-1111-4111-8111-111111111111'
MOCK_TOKEN='SYNTHETIC-NOT-A-MARKET-CREDENTIAL'
def stage(label,fn):
    print('CE START '+label,flush=True)
    try: result=fn()
    except Exception as e:
        msg=str(e)
        m=re.search(r'HTTP (\d{3}), code ([0-9]{1,9}|None)$',msg) or re.search(r'returned code ([0-9]{1,9})$',msg)
        print('CE FAIL '+label+' '+type(e).__name__+(' '+':'.join(m.groups()) if m else ''),flush=True);raise
    print('CE PASS '+label,flush=True);return result
def uid(v):return isinstance(v,str) and bool(uuid.UUID(v))
def native(method,path,token,body=None,headers=None,query=None):
    # Native APIs accept canonical bearer tenant token, not market credential.
    return api(method,path,token,body,headers={'Authorization':'Bearer '+token,**(headers or {})},query=query)
def capture():
    return json.loads(subprocess.check_output(['docker','exec',os.environ['TP819_PROJECT']+'-simulator','/app','capture']))
def wait(fn):
    end=time.monotonic()+180
    while time.monotonic()<end:
        try:
            if fn():return True
        except (RuntimeError,TimeoutError,urllib.error.URLError):pass
        time.sleep(4)
    raise RuntimeError('gate timeout')
def ids_fields(snapshot):
    return {f['identifier']:(f['kind'],f['valueType']['kind'],f['unit'],f['access']) for f in snapshot['model']['fields']}
def main():
    admin,src=init()
    profile=json.loads((pathlib.Path(__file__).parent/'T001-apsystems-ez1.json').read_text())['profiles'][0]
    model=profile['model_draft'];expected={f['identifier']:(f['kind'],f['valueType']['kind'],f['unit'],f['access']) for f in model['fields']}
    created=stage('model-create',lambda:native('POST','/api/v2/thing-model-commands/create',src,{'model':model},headers={'Idempotency-Key':'tp819-ce-native-t001-create'}))
    mid=created['modelID'];assert uid(mid) and created['draftRevision']>=1
    publish_body={'modelID':mid,'expectedDraftRevision':created['draftRevision'],'changelog':'Isolated synthetic only'}
    if created.get('resourcesRevision') is not None:publish_body['expectedResourcesRevision']=created['resourcesRevision']
    pub=stage('model-publish',lambda:native('POST','/api/v2/thing-model-commands/publish',src,publish_body,headers={'Idempotency-Key':'tp819-ce-native-t001-publish'}))
    rev=pub['publishedRevision'];assert rev>=1
    snap=stage('snapshot-read',lambda:native('GET',f'/api/v2/thing-models/{mid}/versions/{rev}',src))
    sid=snap['snapshotID'];assert uid(sid) and ids_fields(snap)==expected
    def config_create():
        c=api('POST','/api/v1/device_config',src,{'name':'TP819-LAB-T001-CE-NATIVE','device_type':'1','protocol_type':'MQTT','device_conn_type':'B'})
        assert uid(c['id']);return c['id']
    cid=stage('device-config-create',config_create)
    initial=api('GET','/api/v1/device_config/'+cid,src);assert initial.get('native_binding_revision') is not None and not initial.get('device_template_id')
    def bindconfig():
        api('PUT','/api/v1/device_config',src,{'id':cid,'native_thing_model_id':mid,'native_thing_model_snapshot_id':sid,'native_thing_model_revision':rev,'native_binding_revision':initial['native_binding_revision']},headers={'Authorization':'Bearer '+src})
        x=api('GET','/api/v1/device_config/'+cid,src)
        assert x['native_thing_model_id']==mid and x['native_thing_model_snapshot_id']==sid and x['native_thing_model_revision']==rev and not x.get('device_template_id')
        return x
    c=stage('device-config-native-bind',bindconfig)
    def stage_service_bind(token,config_id,label,portable=False):
        plugin=api('GET','/api/v1/service/plugin/info',token,query={'service_identifier':'http-poll'})
        plugin_id=plugin['id'];assert uid(plugin_id)
        form=api('GET','/api/v1/service/access/voucher/form',token,query={'service_plugin_id':plugin_id})
        assert 'poll_config' in json.dumps(form)
        # Explicit operator mapping: package did NOT automatically create service access.
        cfg=profile['poll_config'].copy();cfg['endpoint']='http://172.31.219.240:8080/getOutputData';cfg['interval_seconds']=10
        voucher=json.dumps({'poll_config':cfg},separators=(',',':'))
        if portable:
            for badcidr in ('172.31.219.241/32','0.0.0.0/0'):
                wrong={'device_config_id':config_id,'endpoint':cfg['endpoint'],'authorized_cidr':badcidr,'operation_key':'tp819-ce-denied-cidr-'+badcidr.replace('/','-')}
                try:api('POST','/api/v1/device/template/market/portable-http-service/access',token,wrong)
                except RuntimeError:pass
                else:raise AssertionError('mismatched CIDR accepted')
            print('CE PASS denied-owner-cidr-mismatch',flush=True)
            outside={'device_config_id':config_id,'endpoint':'http://172.31.219.241:8080/getOutputData','authorized_cidr':'172.31.219.241/32','operation_key':'tp819-ce-denied-installed-cidr'}
            try:api('POST','/api/v1/device/template/market/portable-http-service/access',token,outside)
            except RuntimeError:print('CE PASS denied-outside-installed-allowlist',flush=True)
            else:raise AssertionError('endpoint outside installed owner allowlist accepted')

            params={'device_config_id':config_id,'endpoint':cfg['endpoint'],'authorized_cidr':'172.31.219.240/32','operation_key':'tp819-ce-t001-target-portable'}
            a=api('POST','/api/v1/device/template/market/portable-http-service/access',token,params)
            again=api('POST','/api/v1/device/template/market/portable-http-service/access',token,params)
            assert again['id']==a['id']
            access_list=api('GET','/api/v1/service/access/list',token,query={'service_plugin_id':plugin_id,'page':1,'page_size':20})
            hits=[r for r in access_list['list'] if r['id']==a['id']]
            assert len(hits)==1 and json.loads(hits[0]['voucher'])==json.loads(voucher)
            voucher=hits[0]['voucher']
            print('CE PASS exact-target-voucher-and-idempotent-instance',flush=True)
        else:
            a=api('POST','/api/v1/service/access',token,{'name':'TP819-LAB-'+label,'service_plugin_id':plugin_id,'voucher':voucher},headers={'Idempotency-Key':'tp819-ce-t001-'+label+'-access'})
        records=api('GET','/api/v1/service/access/device/list',token,query={'voucher':voucher,'page':1,'page_size':10})['list']
        assert len(records)==1
        r=records[0]
        got=api('POST','/api/v1/device/service/access/batch',token,{'service_access_id':a['id'],'device_list':[{'device_name':'TP819-LAB-'+label,'device_number':r['device_number'],'device_config_id':config_id,'protocol_config':r['protocol_config']}]})
        if isinstance(got,list) and len(got)==1:did=got[0]['id']
        else:
            rs=api('GET','/api/v1/device/list',token,query={'name':'TP819-LAB-'+label,'page':1,'page_size':10})['list']
            hits=[x for x in rs if x.get('name')=='TP819-LAB-'+label];assert len(hits)==1;did=hits[0]['id']
        assert uid(did)
        return {'device_id':did,'voucher':voucher,'device_number':r['device_number'],'access_id':a['id']}
    source_info=stage('source-actual-linked-service',lambda:stage_service_bind(src,cid,'SOURCE'))
    # Explicit normal tenant GET must reach the private mock before any POST.
    def market_preflight():
        x=api('GET','/api/v1/device/template/market/list',src,query={'page':1,'page_size':10})
        z=capture();assert z['list_seen'] is True and z['package'] is None
        return x
    stage('private-mock-market-preflight',market_preflight)
    account={'email':'tp819-lab-native-import@example.invalid','password':'Aa9!'+secrets.token_hex(12)}
    api('POST','/api/v1/user',admin,{**account,'name':'TP819 Native Import Tenant','phone_number':'2025550101','remark':'isolated local-only test tenant'})
    dst=login(account)
    other_plugin=api('GET','/api/v1/service/plugin/info',dst,query={'service_identifier':'http-poll'})
    other=api('POST','/api/v1/service/access',dst,{'name':'lab unauthorized-source-test','service_plugin_id':other_plugin['id'],'voucher':source_info['voucher']},headers={'Idempotency-Key':'tp819-ce-other-tenant-access'})
    user={'email':'tp819-lab-native-nonowner@example.invalid','password':'Aa9!'+secrets.token_hex(12)}
    api('POST','/api/v1/user',src,{**user,'name':'TP819 Nonowner Tenant User','phone_number':'2025550102','remark':'isolated local-only test user'})
    unprivileged=login(user)
    for actor,source_id,label in ((src,other['id'],'denied-cross-tenant-source'),(src,'33333333-3333-4333-8333-333333333333','denied-fabricated-source'),(unprivileged,source_info['access_id'],'denied-nonowner-source')):
        bad={'device_config_id':cid,'portable_service_access_id':source_id,'market_token':MOCK_TOKEN,'market_name':'TP819-LAB-DENIED','brand':'APsystems','model':'EZ1','category':'default','version':'1.0.0'}
        try:api('POST','/api/v1/device/template/market/publish',actor,bad,headers={'Authorization':'Bearer '+actor})
        except RuntimeError:pass
        else:raise AssertionError('unowned source accepted')
        assert capture()['package'] is None
        print('CE PASS '+label,flush=True)

    no_source={'device_config_id':cid,'market_token':MOCK_TOKEN,'market_name':'TP819-LAB-LEGACY-DENIED','brand':'APsystems','model':'EZ1','category':'default','version':'1.0.0'}
    try:api('POST','/api/v1/device/template/market/publish',src,no_source,headers={'Authorization':'Bearer '+src})
    except RuntimeError:print('CE PASS denied-linked-legacy-source-omission',flush=True)
    else:raise AssertionError('linked P001 legacy template publication accepted')
    assert capture()['package'] is None
    def publish_market():
        x=api('POST','/api/v1/device/template/market/publish',src,{'device_config_id':cid,'portable_service_access_id':source_info['access_id'],'market_token':MOCK_TOKEN,'market_name':'TP819-LAB-T001 CE native package','brand':'APsystems','model':'EZ1','category':'default','version':'1.0.0','author':'ThingsPanel lab only','description':'Synthetic read-only acceptance; not a listing'},headers={'Authorization':'Bearer '+src})
        z=capture();captured=z['package'];assert isinstance(captured,dict) and captured['source_template_id']==cid and captured['version']=='1.0.0'
        return captured
    pkg=stage('official-tenant-publisher-to-mock',publish_market)
    dep=json.loads(pkg['template_definition']['native_thing_model'])
    assert dep['source_model_id']==mid and dep['source_snapshot_id']==sid and dep['source_revision']==rev and dep['source_checksum']==snap['checksum']
    assert pkg['template_definition']['native_thing_model_encoding']=='raw-json-string-v1'
    assert ids_fields({'model':dep['model']})==expected
    pcfg=pkg['device_config']
    pdeps=pkg.get('plugin_dependencies') or []
    # Actual package not made up; verify what exporter preserved versus runtime requirements.
    desc=(pcfg.get('additional_info') or {}).get('portable_http_service_v1') or {}
    poll_portable=desc.get('profile')=='apsystems-ez1-pv-v1' and desc.get('endpoint_path')=='/getOutputData' and 'poll_config' in desc and 'endpoint' not in desc['poll_config']
    real_dep=pdeps==[{'plugin_name':'http-poll','plugin_type':'service','min_version':'1.0.1','required':True}]
    print('CE RESULT portable-poll-config '+str(poll_portable).lower(),flush=True)
    print('CE RESULT p001-plugin-dependency '+str(real_dep).lower(),flush=True)
    # Actual package exported through normal product path, only synthetic IDs and no credential or real IP.
    payload=json.dumps(pkg,ensure_ascii=False)
    assert MOCK_TOKEN not in payload and '172.31.219.240' not in payload and source_info['access_id'] not in payload
    assert poll_portable and real_dep
    evidence=pathlib.Path(os.environ['TP819_EVIDENCE']);p=evidence/'native-proof.json'
    proof={'synthetic_only':True,'actual_official_export_to_private_market_capture':True,'market_submitted':False,
      'stock_ce_source':'333504939eac3723af937ed5e5171f3ecc3a0dc1','source_native_snapshot':snap,
      'captured_native_package':pkg,'portable_poll_config':poll_portable,'p001_dependency_present':real_dep}
    def save():p.write_text(json.dumps(proof,ensure_ascii=False,indent=2));p.chmod(0o644)
    save()
    api('DELETE','/api/v1/device/'+source_info['device_id'],src)
    api('DELETE','/api/v1/service/access/'+other['id'],dst)
    # Second isolated tenant: real official importer from lab mock; no public publishing or actual market account.
    def install():
        x=api('POST','/api/v1/device/template/market/install',dst,{'market_template_id':FAKE_MARKET_ID,'version':'1.0.0','market_token':MOCK_TOKEN},headers={'Authorization':'Bearer '+dst})
        assert capture()['download_seen'] is True
        return x
    installed=stage('official-import-second-tenant',install)
    destid=installed['device_config_id'];assert uid(destid) and destid!=cid and installed.get('portable_service_access_required') is True and not installed.get('missing_plugins')
    dest=api('GET','/api/v1/device_config/'+destid,dst)
    dmid=dest['native_thing_model_id'];dsid=dest['native_thing_model_snapshot_id'];drev=dest['native_thing_model_revision']
    assert uid(dmid) and uid(dsid) and dmid!=mid and dsid!=sid and not dest.get('device_template_id')
    dsnap=stage('imported-native-snapshot-read',lambda:native('GET',f'/api/v2/thing-models/{dmid}/versions/{drev}',dst))
    assert dsnap['snapshotID']==dsid and ids_fields(dsnap)==expected
    proof.update({'target_native_snapshot':dsnap,'target_config_id':destid,'official_import_pass':True,
        'missing_plugins':installed.get('missing_plugins',[])})
    save()
    # Cross-tenant source config must not be remappable by the new tenant.
    try:api('POST','/api/v1/device/template/market/portable-http-service/access',dst,{'device_config_id':cid,'endpoint':'http://172.31.219.240:8080/getOutputData','authorized_cidr':'172.31.219.240/32','operation_key':'tp819-ce-cross-tenant-denied'})
    except RuntimeError:print('CE PASS denied-cross-tenant-config',flush=True)
    else:raise AssertionError('cross-tenant mapping accepted')
    target_user={'email':'tp819-lab-target-nonowner@example.invalid','password':'Aa9!'+secrets.token_hex(12)}
    api('POST','/api/v1/user',dst,{**target_user,'name':'TP819 Native Target User','phone_number':'2025550103','remark':'isolated local-only user'})
    target_unprivileged=login(target_user)
    try:api('POST','/api/v1/device/template/market/portable-http-service/access',target_unprivileged,{'device_config_id':destid,'endpoint':'http://172.31.219.240:8080/getOutputData','authorized_cidr':'172.31.219.240/32','operation_key':'tp819-ce-denied-target-user'})
    except RuntimeError:print('CE PASS denied-target-nonowner',flush=True)
    else:raise AssertionError('target tenant nonowner accepted')
    info=stage('target-portable-service-remapping',lambda:stage_service_bind(dst,destid,'T001-TARGET',portable=True))
    assert info['access_id']!=source_info['access_id']
    subprocess.run(['python3','tools/scope_sync.py','once','--stack-dir',os.getcwd()],check=True,stdout=subprocess.DEVNULL)
    expected_values={'pv1_power':120,'pv2_power':200,'pv_power':320,'pv1_energy':12,'pv2_energy':23,'pv_energy':35}
    def current():
        rows=api('GET','/api/v1/telemetry/datas/current/'+info['device_id'],dst)
        vals={r['key']:r['value'] for r in rows if r.get('device_id')==info['device_id'] and r.get('ts') is not None}
        return all(isinstance(vals.get(k),(int,float)) and math.isclose(vals[k],v,abs_tol=1e-8) for k,v in expected_values.items())
    def hist():
        now=int(time.time())
        return all(any(r.get('device_id')==info['device_id'] and r.get('key')==k and isinstance(r.get('value'),(float,int)) and math.isclose(r['value'],v,abs_tol=1e-8) for r in (api('GET','/api/v1/telemetry/datas/history',dst,query={'device_id':info['device_id'],'key':k,'start_time':now-600,'end_time':now+2}) or [])) for k,v in expected_values.items())
    def online():
        x=api('GET','/api/v1/device/online/status/'+info['device_id'],dst);return x.get('is_online')==1 and x.get('device_status')==1
    def unbound():
        rs=api('GET','/api/v1/service/access/device/list',dst,query={'voucher':info['voucher'],'page':1,'page_size':10})['list']
        return any(r['device_number']==info['device_number'] and not r.get('is_bind') for r in rs)
    stage('target-current',lambda:wait(current));stage('target-history',lambda:wait(hist));stage('target-online',lambda:wait(online))
    def cleanup():
        api('DELETE','/api/v1/device/'+info['device_id'],dst)
        return wait(unbound)
    stage('target-unbind',cleanup)
    proof['target_portable_service_mapping_and_actual_telemetry_pass']=True;save()
    # Require both portable descriptor and P001 service dependency.
    if not poll_portable or not real_dep:
        print('CE BLOCKER portable-service-config-or-dependency-not-exported',flush=True)
        raise RuntimeError('native package lacks complete portable P001 service configuration')
if __name__=='__main__':main()
