#!/usr/bin/env python3
import pathlib,sys,shutil
h=pathlib.Path(sys.argv[1]);repo=pathlib.Path(sys.argv[2]);ci=h/'ci/v1410'
shutil.copyfile(repo/'ci/tp819-portable-p001/native_ce_t001.py',ci/'native_ce_t001.py')
p=ci/'run.sh';s=p.read_text()
a='step pull-official-images docker compose pull'
assert s.count(a)==1
s=s.replace(a,a+r'''
STAGE=select-local-ce-candidate
python3 - <<'PYBACKEND'
from pathlib import Path
import re
p=Path('docker-compose.yml');s=p.read_text()
pattern=r'(?m)^(  backend:\n    image: ).*$'
s,n=re.subn(pattern,r'\g<1>tp819-ce-portable-p001:local',s)
assert n==1
p.write_text(s)
PYBACKEND
note "candidate CE backend local image $(docker image inspect tp819-ce-portable-p001:local --format '{{.Id}}')"
''')
start='step start-official-stack docker compose up -d --pull never --wait --wait-timeout 360'
assert s.count(start)==1
s=s.replace(start,start+r'''
STAGE=verify-running-ce-candidate
running_backend=$(docker compose ps -q backend)
candidate_id=$(docker image inspect tp819-ce-portable-p001:local --format '{{.Id}}')
[[ -n "$running_backend" && "$(docker inspect "$running_backend" --format '{{.Image}}')" == "$candidate_id" ]]
note "PASS running exact CE candidate backend $candidate_id; remaining official stock services unchanged"
''')
s=s.replace("note 'PASS actual platform Web/native APIs, scheduler, notification authentication, backend API v1.4.9'","note 'PASS candidate CE backend with exact stock v1.4.10 other components and API v1.4.9 version compatibility'")
s=s.replace('target-authorized-manual-service-mapping|target-current','source-actual-linked-service|denied-cross-tenant-source|denied-fabricated-source|denied-nonowner-source|denied-linked-legacy-source-omission|denied-owner-cidr-mismatch|denied-outside-installed-allowlist|denied-target-nonowner|exact-target-voucher-and-idempotent-instance|denied-cross-tenant-config|target-portable-service-remapping|target-current')
s=s.replace("P001 real platform acceptance: Linux x86_64 GitHub-hosted Docker Engine, no registry/market publication, synthetic fixtures only","CE candidate portable P001 acceptance: Linux x86_64 disposable GitHub runner; no registry/market publication")
p.write_text(s)
