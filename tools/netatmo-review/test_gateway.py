#!/usr/bin/env python3
"""Real ephemeral Nginx test using exact generated public location block."""
import json
import os
import pathlib
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.request
from prepare_gateway import generate

installer=pathlib.Path(sys.argv[1])
a=(installer/'niginx.conf').read_text()
b=(installer/'docker-compose.yml').read_text()
n,c=generate(a,b)
assert n.count('location ^~ /api/v1/plugin/netatmo/')==1
assert all(k not in c for k in ('TP_PORT_BACKEND:-9999','TP_PORT_POSTGRES:-5555','TP_PORT_REDIS:-6379'))
for altered in (a.replace('location /api {','location /api2 {'),a+a):
    try: generate(altered,b)
    except ValueError: pass
    else: raise AssertionError('unexpected gateway layout accepted')
# Exact generated public location subset with local test upstreams. Never invoke a live deployment.
section=n.split('        # Netatmo review:',1)[1].split('        location /api {',1)[0]
section='        # Netatmo review:'+section
with tempfile.TemporaryDirectory() as tmp:
    d=pathlib.Path(tmp)
    (d/'index.html').write_text('fixture frontend')
    (d/'nginx.conf').write_text('events {}\nhttp { access_log /var/log/nginx/access.log combined; server { listen 8080; root /usr/share/nginx/html;\n'+section+'''
        location /api { proxy_pass http://backend:9999; }
        location /automation-core/ { proxy_pass http://encore-api:9999/; }
        location / { return 404; }
    }}\n''')
    network='ntm-review-'+str(os.getpid())
    proxy=network+'-proxy'
    backend=network+'-backend'
    def run(*args):
        return subprocess.check_output(['docker',*args],text=True)
    try:
        run('network','create',network)
        upstream='''from http.server import BaseHTTPRequestHandler,HTTPServer
import json
class H(BaseHTTPRequestHandler):
 def do_POST(self):
  body=json.dumps({'path':self.path,'origin':self.headers.get('Origin'),'site':self.headers.get('Sec-Fetch-Site'),'token':self.headers.get('X-Token')}).encode()
  self.send_response(200); self.send_header('Content-Type','application/json'); self.end_headers(); self.wfile.write(body)
 def do_GET(self):self.do_POST()
HTTPServer(('0.0.0.0',9999),H).serve_forever()
'''
        run('run','-d','--name',backend,'--network',network,'--network-alias','backend','--network-alias','encore-api','python:3.12-alpine','python','-c',upstream)
        run('run','-d','--name',proxy,'--network',network,'-p','127.0.0.1:18884:8080','-v',str(d/'nginx.conf')+':/etc/nginx/nginx.conf:ro','-v',str(d/'index.html')+':/usr/share/nginx/html/index.html:ro','nginx:1.27-alpine')
        def request(path,post=False):
            q=urllib.request.Request('http://127.0.0.1:18884'+path,data=b'{}' if post else None,headers={'Origin':'https://panel.example.test','Sec-Fetch-Site':'same-origin','X-Token':'fixture-token','Content-Type':'application/json'})
            try: r=urllib.request.urlopen(q,timeout=3)
            except urllib.error.HTTPError as exc: r=exc
            with r:return r.status,r.headers, r.read()
        for _ in range(50):
            try:
                if request('/api/health')[0]==200:break
            except OSError:pass
            time.sleep(.2)
        else:raise AssertionError('proxy not ready')
        for path in ['/api/v1/plugin/netatmo','/api/v1/plugin/netatmo/poll','/api/v1/plugin/netatmo%2Fpoll','/api/v1/plugin//netatmo/poll','/automation-core/api/v1/plugin/netatmo/poll','/automation-core/api/v1/service/access/netatmo/finish']:
            assert request(path,True)[0]==404,path
        status,headers,body=request('/api/v1/service/access/netatmo/connect',True)
        assert status==200 and headers['Cache-Control']=='no-store' and headers['Referrer-Policy']=='no-referrer'
        data=json.loads(body); assert data['origin']=='https://panel.example.test' and data['site']=='same-origin' and data['token']=='fixture-token'
        status,headers,body=request('/service-access/netatmo-return?code=secret-fixture&state=secret-state')
        assert status==200 and headers['Cache-Control']=='no-store' and headers['Referrer-Policy']=='no-referrer' and body==b'fixture frontend'
        logs=subprocess.check_output(['docker','logs',proxy],stderr=subprocess.STDOUT,text=True)
        assert '/api/health' in logs
        assert 'secret-fixture' not in logs and 'secret-state' not in logs and 'netatmo/connect' not in logs
        print('PASS real Nginx public runtime and alternate prefix denied, browser headers preserved, callback no-store/no-referrer/query not logged; backend/PG/Redis host publication removed from exact derived Compose')
    finally:
        for name in (proxy,backend):
            subprocess.run(['docker','rm','-f',name],stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL)
        subprocess.run(['docker','network','rm',network],stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL)
