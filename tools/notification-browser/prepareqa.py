import pathlib,shutil
P=pathlib.Path
old=P('templates')
for test,port in [('fresh',16480),('upgrade',16490)]:
 for channel in (['generic','wecom'] if test=='upgrade' else ['generic']):
  d=P(test+'-'+channel);d.mkdir(exist_ok=True)
  def transform(s):
   return s.replace('tp-wecom-formal147','tp-generic-'+test).replace('16516',str(port)).replace('wecom-platform@example.invalid',channel+'-platform@example.invalid').replace('wecom-tenant@example.invalid',channel+'-tenant@example.invalid')
  for f in ('setup.py','run-hydro.py','setup-policy.py','hydro.py','native.sql','legacy.sql'):
   s=transform((old/('formal147-api' if f in ('setup.py','run-hydro.py') else 'formal147-hydro')/f).read_text())
   s=s.replace("here.parent/'formal147-hydro'/","here/").replace("147正式镜像企业微信模拟群",'兼容模拟群')
   if channel=='generic':
    s=s.replace('13800000000','13800000001').replace('wecomqa-', 'genericqa-').replace('thingspanel.wecom','qa148.robot').replace('兼容模拟群','通用水位模拟群').replace('企业微信群','水位模拟群').replace('企业微信水位模拟','通用水位模拟').replace("container('notification-wecom')","container('notification-gateway')").replace('https://notification-wecom:5443','https://notification-gateway:5443').replace('{"mock_mode":true}','{"mode":"simulate"}').replace("{'mock_mode':True}","{'mode':'simulate'}").replace("{'mock_mode': True}","{'mode': 'simulate'}").replace("d.attempt_count=1","d.attempt_count=1 AND d.simulated AND d.provider_message_id LIKE 'simulated-%'")
    if test=='upgrade' and f=='setup.py':
     s=s.replace("api('POST','/api/v1/tenant/super-admin/init',dict(email=s['admin'],password=s['password'],confirm_password=s['password']))","prior=json.loads((here.parent/'upgrade-wecom'/'private.json').read_text());s['admin']=prior['admin'];s['password']=prior['password'];save()")
   (d/f).write_text(s)
