import json,os,subprocess,sys
from pathlib import Path
here=Path(__file__).parent
s=json.loads((here/'private.json').read_text())
env=dict(os.environ,TP_FIXTURE_TOKEN=s['tenant_token'],TP_FIXTURE_TENANT=s['tenant_id'],TP_FIXTURE_INSTANCE=s.get('instance_id',''))
script=here.parent/'formal147-hydro'/('setup-policy.py' if sys.argv[1]=='policy' else 'hydro.py')
args=[] if sys.argv[1]=='policy' else [sys.argv[1].split("-")[0], "--run", "water-2" if sys.argv[1].endswith("-again") else "water-1"]
raise SystemExit(subprocess.call([sys.executable,str(script),*args],env=env))
