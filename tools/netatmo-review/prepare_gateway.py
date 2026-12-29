#!/usr/bin/env python3
"""Generate candidate-only gateway from the exact official installer source.
Never modifies an installation or source checkout. No secrets are read.
"""
import argparse
import hashlib
import pathlib
import re

def generate(nginx: str, compose: str):
    # Only amend the exact main browser server, before its generic proxy.
    marker = '        location /api {\n'
    if nginx.count(marker) != 1:
        raise ValueError('Unexpected installer public proxy contract')
    settings = '''        # Netatmo review: only the private managed network has runtime access.
        location = /api/v1/plugin/netatmo { access_log off; return 404; }
        location ^~ /api/v1/plugin/netatmo/ { access_log off; return 404; }
        location = /automation-core/api/v1/plugin/netatmo { access_log off; return 404; }
        location ^~ /automation-core/api/v1/plugin/netatmo/ { access_log off; return 404; }
        location = /api/v1/service/access/netatmo { access_log off; return 404; }
        # The alternate native proxy must not bypass browser route privacy.
        location = /automation-core/api/v1/service/access/netatmo { access_log off; return 404; }
        location ^~ /automation-core/api/v1/service/access/netatmo/ { access_log off; return 404; }
        location ^~ /api/v1/service/access/netatmo/ {
            access_log off;
            error_log /dev/null crit;
            client_max_body_size 8k;
            proxy_cache off;
            proxy_pass http://backend:9999;
            proxy_set_header Host $http_host;
            proxy_set_header Origin $http_origin;
            proxy_set_header Sec-Fetch-Site $http_sec_fetch_site;
            proxy_set_header X-Token $http_x_token;
            proxy_hide_header Cache-Control;
            proxy_hide_header Referrer-Policy;
            add_header Cache-Control "no-store" always;
            add_header Referrer-Policy "no-referrer" always;
        }
        location = /service-access/netatmo-return {
            access_log off;
            error_log /dev/null crit;
            add_header Cache-Control "no-store" always;
            add_header Referrer-Policy "no-referrer" always;
            try_files /index.html =404;
        }

'''
    # Reject changed backend layout rather than leave a direct public port.
    pattern = r'(?m)^  backend:\n(    image: [^\n]+\n)    ports:\n    - \$\{TP_PORT_BACKEND:-9999\}:9999\n'
    compose, count = re.subn(pattern, r'  backend:\n\1', compose)
    if count != 1:
        raise ValueError('Unexpected installer backend publication contract')
    # Native platform PG and Redis carry consent, encrypted material and
    # live session markers. The review stack needs no external DB/cache port.
    for key,port,default in [('POSTGRES','5432','5555'),('REDIS','6379','6379')]:
        pattern=rf'(?m)^    ports:\n    - \$\{{TP_PORT_{key}:-{default}\}}:{port}\n'
        compose,count=re.subn(pattern,'',compose)
        if count!=1:
            raise ValueError('Unexpected installer private data service publication contract')
    # Other direct reverse proxy/host publication is not authorized for the pilot.
    encore = re.split(r'(?m)^  [A-Za-z0-9_-]+:\s*$', compose.split('\n  encore-api:\n',1)[1],maxsplit=1)[0]
    if re.search(r'(?m)^    ports:', encore):
        raise ValueError('Unexpected public Encore port')
    return nginx.replace(marker, settings + marker), compose

def main():
    p = argparse.ArgumentParser()
    p.add_argument('--installer',type=pathlib.Path,required=True)
    p.add_argument('--out',type=pathlib.Path,required=True)
    args = p.parse_args()
    a=(args.installer/'niginx.conf').read_text()
    b=(args.installer/'docker-compose.yml').read_text()
    n,c=generate(a,b)
    if args.out.resolve()==args.installer.resolve():
        raise ValueError('Do not edit original installation')
    args.out.mkdir(parents=True,exist_ok=True)
    (args.out/'niginx.conf').write_text(n)
    (args.out/'docker-compose.yml').write_text(c)
    for name,body in [('niginx.conf',n),('docker-compose.yml',c)]:
        print(name,hashlib.sha256(body.encode()).hexdigest())

if __name__=='__main__':
    main()
