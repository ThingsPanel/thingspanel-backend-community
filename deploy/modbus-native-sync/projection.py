import os,json,time,uuid,urllib.request,urllib.error
import psycopg
ENV=os.environ
BACKEND=os.environ.get('MODBUS_BACKEND_URL','http://backend:9999').rstrip('/')
def post(url,data,headers={}):
 req=urllib.request.Request(url,json.dumps(data).encode(),{'Content-Type':'application/json',**headers})
 with urllib.request.urlopen(req,timeout=12) as response:return json.load(response)
def addr(service):return service
PROVIDERS=os.environ['TRUSTED_PROVIDER_IDS'].split(',');[uuid.UUID(x) for x in PROVIDERS]
confirmed={}
while True:
 try:
  with psycopg.connect(ENV['MODBUS_METADATA_DATABASE_URL'],autocommit=True) as db:
   devices=db.execute("""SELECT d.id::text,d.tenant_id::text,d.name,d.device_number,d.device_kind,t.id::text,t.tags,t.configuration,b.device_parameters,gm.gateway_device_id::text,gm.subdevice_address,(d.deleted_at IS NULL AND d.administrative_state='enabled' AND t.deleted_at IS NULL AND t.administrative_state='enabled')
    FROM devices d JOIN device_access_bindings b ON b.device_id=d.id AND b.tenant_id=d.tenant_id
    JOIN device_access_templates t ON t.id=b.template_id AND t.tenant_id=b.tenant_id
    LEFT JOIN gateway_memberships gm ON gm.child_device_id=d.id AND gm.tenant_id=d.tenant_id
    WHERE t.configuration->'access'->>'providerId'=ANY(%s)
    ORDER BY CASE WHEN d.device_kind='gateway' THEN 0 ELSE 1 END""",(PROVIDERS,)).fetchall()
   for did,tenant,name,number,kind,tid,tags,cfg,params,gid,subaddr,enabled in devices:
    try:
     headers={'Authorization':'Bearer '+ENV['TP_AUTOMATION_TOKEN'],'X-Automation-Deployment':ENV.get('TP_DEPLOYMENT_ID','community'),'X-Automation-Tenant':tenant}
     if not enabled:
      if confirmed.get(did)=='disabled':continue
      response=post(BACKEND+'/internal/automation/runtime-modbus/disable',{'deviceId':did},headers)
      if response.get('code')!=200:raise ValueError('disable unconfirmed')
      try:post(ENV.get('MODBUS_PLUGIN_URL','http://tp-plugin-modbus:1503')+'/api/v1/device/disconnect',{'device_id':gid if kind=='subdevice' else did})
      except Exception:pass
      confirmed[did]='disabled'
      print(json.dumps({'deviceId':did,'projection':'disabled'}),flush=True)
      continue
     body=dict(deviceId=did,templateId=tid,name=name,deviceNumber=number,deviceKind=kind,gatewayId=gid or '',subdeviceAddress=subaddr or '',registrationPacket=params.get('reg_pkg',''),parameters=cfg['access']['parameters'],onlinePolicy=cfg['access'].get('onlinePolicy'),host=params.get('host',''),port=params.get('port',0),unitId=params.get('unitId',0))
     for tag in tags or []:
      if isinstance(tag,str) and tag.startswith('market:'):
       try:body['marketTemplateId']=str(uuid.UUID(tag[7:]))
       except ValueError:continue
       body['marketModelId']=(cfg.get('model') or {}).get('modelId','')
       break
     fingerprint=json.dumps(body,sort_keys=True)
     if confirmed.get(did)==fingerprint: continue
     headers={'Authorization':'Bearer '+ENV['TP_AUTOMATION_TOKEN'],'X-Automation-Deployment':ENV.get('TP_DEPLOYMENT_ID','community'),'X-Automation-Tenant':tenant}
     response=post(BACKEND+'/internal/automation/runtime-modbus/project',body,headers)
     if response.get('code')!=200:raise ValueError('projection unconfirmed')
     provider=str(uuid.uuid5(uuid.NAMESPACE_OID,'thingspanel/community/runtime/'+ENV.get('TP_DEPLOYMENT_ID','community')))
     db.execute("""UPDATE device_access_bindings SET runtime_provider_id=%s,runtime_namespace='community',runtime_external_id=%s WHERE tenant_id=%s AND device_id=%s AND (runtime_external_id IS NULL OR runtime_external_id=%s)""",(provider,did,tenant,did,did))
     if kind=='subdevice' or (did in confirmed and confirmed[did]!='disabled'):
      try:post(ENV.get('MODBUS_PLUGIN_URL','http://tp-plugin-modbus:1503')+'/api/v1/device/disconnect',{'device_id':gid if kind=='subdevice' else did})
      except Exception:pass
     confirmed[did]=fingerprint
     print(json.dumps({'deviceId':did,'projection':'confirmed'}),flush=True)
    except Exception as error:
     confirmed.pop(did,None)
     # A rejected update must not leave the old target collecting indefinitely.
     try:post(BACKEND+'/internal/automation/runtime-modbus/disable',{'deviceId':did},headers)
     except Exception:pass
     print(json.dumps({'deviceId':did,'projection':'rejected','errorType':type(error).__name__}),flush=True)

 except Exception as e: print(type(e).__name__,flush=True)
 time.sleep(3)
