from pathlib import Path
from playwright.sync_api import sync_playwright
import json,sys,re,time
d=Path(sys.argv[1]);group='generic' in str(d);upgrade='upgrade' in str(d);mode=sys.argv[2]
data=json.loads((d/'private.json').read_text())
origin='http://127.0.0.1:'+('16490' if upgrade else '16480')
name='通用水位模拟群' if group else '兼容模拟群'
pid='qa148.robot' if group else 'thingspanel.wecom'
def save(stage):
 p.wait_for_timeout(650)
 text=p.locator('body').inner_text()
 (d/(stage+'.txt')).write_text(text)
 p.screenshot(path=str(d/(stage+'.png')),full_page=True)
 print(stage,flush=True)
def btn(label,where=None):
 return (where or p).get_by_role('button',name=label,exact=True)
def click(label,where=None,timeout=16000):
 btn(label,where).click(timeout=timeout)
def txt(t):return p.get_by_text(t,exact=True)
def act():
 p.goto(origin+'/login')
 p.get_by_placeholder('请输入邮箱/手机号').fill(data['tenant' if mode=='records' else 'admin'])
 p.get_by_placeholder('请输入密码').fill(data['password'])
 click('登录')
 p.wait_for_url(origin+'/home',timeout=40000)
 if mode=='records':
  p.goto(origin+'/alarm/notification-record')
  p.wait_for_timeout(3500)
  txt('按接收目标查看投递明细').click()
  p.wait_for_timeout(1800)
  save('records')
  if group:
   p.get_by_text('模拟记录：未实际外发，不代表真实送达',exact=False).nth(1).wait_for()
   print('verified simulation notices for trigger and recovery')
  return
 p.goto(origin+'/resource-hub/plugins?category=notification')
 btn('本地').wait_for()
 p.wait_for_timeout(1800)
 if mode=='install':
  click('可安装');p.get_by_text('水位模拟机器人' if group else '企业微信群机器人',exact=False).first.wait_for(timeout=45000)
  save('available')
  card=p.locator('article.plugin-tile').filter(has_text=pid)
  if not card.count():card=p.get_by_role('row').filter(has_text='水位模拟机器人' if group else '企业微信群机器人')
  if not card.count():card=p.locator('.n-card').filter(has_text=pid).last
  with p.expect_response(lambda r:r.url.endswith('/notification-plugin-installations') and r.request.method=='POST',timeout=140000) as wait:
   click('安装',card)
  print('install',wait.value.status,flush=True)
  if wait.value.status!=200:raise Exception(str(wait.value.json())[:220])
  save('installed');click('本地')
 if mode in ('install','grant','channel','enable','verify'):
  p.get_by_text(pid,exact=False).first.wait_for(timeout=45000);save('local')
  card=p.locator('article.plugin-tile').filter(has_text=pid)
  if not card.count():card=p.get_by_role('row').filter(has_text=pid)
  if not card.count():card=p.locator('.n-card').filter(has_text=pid).last
  click('配置',card);save('grant')
  if mode in ('install','grant'):
   inp=p.get_by_label('选择租户',exact=True);inp.click();inp.fill(data['tenant'])
   p.get_by_text(data['tenant'],exact=False).last.click()
   click('授权使用');txt('已开通').first.wait_for(timeout=30000)
  save('granted');click('配置渠道');p.wait_for_timeout(1900);save('channels')
  if mode not in ('enable','verify'):
   p.get_by_role('button',name=re.compile('^配置.*(水位模拟机器人|企业微信群机器人|qa148|Offline simulation)')).first.click()
   p.get_by_role('textbox',name='渠道名称',exact=True).fill(name)
   save('new-account')
   if not group:assert p.get_by_role('switch',name=re.compile('^模拟模式')).get_attribute('aria-checked')=='true'
   else:
    print(p.locator('input:visible').evaluate_all("els=>els.map(x=>[x.placeholder,x.type,x.getAttribute('aria-label')])"))
    p.locator('input[type=password]:visible').last.fill('test-secret')
    field=p.locator('.n-select:has(input[aria-label="mode"])')
    field.click()
    txt('simulate').last.click(timeout=8000)
    field.get_by_text('simulate',exact=True).first.wait_for()
   click('校验配置');p.get_by_role('dialog').get_by_text('配置校验通过。',exact=True).wait_for(timeout=25000);save('validated')
   click('保存',p.get_by_role('dialog'))
  row=p.get_by_role('row').filter(has_text=name)
  if mode=='verify':row.get_by_text('已启用',exact=True).wait_for();save('verified');return
  row.get_by_text('已停用',exact=True).wait_for();click('配置',row)
  toggle=p.get_by_role('switch',name='启用渠道',exact=True)
  assert toggle.get_attribute('aria-checked')=='false';toggle.click();click('保存',p.get_by_role('dialog'))
  row.get_by_text('已启用',exact=True).wait_for();save('enabled')
with sync_playwright() as pw:
 b=pw.chromium.launch(headless=True,args=['--no-proxy-server'])
 p=b.new_page(viewport={'width':1540,'height':960},locale='zh-CN')
 p.set_default_timeout(18000)
 p.on('pageerror',lambda e:print('error',str(e)[:130]))
 p.on('response',lambda r:print(r.status,r.url.split('?')[0],flush=True) if r.status>=400 and origin in r.url else None)
 try:act()
 except Exception:
  save('fail-'+mode)
  print('validation',p.locator('.n-alert-body__content,.n-form-item-feedback').all_text_contents()[-8:]);print('buttons',p.get_by_role('button').all_text_contents()[-30:])
  raise
 finally:b.close()
