set -eu
base=$PWD
cd ../../notification-adapters
for type in robot; do
id=$1.$type
for version in 1.0.0; do
flags="-X main.id=$id -X main.version=$version"
go run -ldflags "$flags" "$base/browserFixture.go" manifest >"$base/manifest"
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags "$flags" -o "$base/fixture" "$base/browserFixture.go"
python3 - "$base" <<'PY'
import json,sys
p=sys.argv[1]
m=json.load(open(p+'/manifest'))
ui={"simulation":{"configField":"mode","equals":"simulate"}}
if m["channels"]==["im"]:ui["recipient"]={"fixed":{"kind":"chat_id","address":"default"}}
json.dump(dict(pluginId=m["plugin_id"],pluginVersion=m["plugin_version"],channel=m["channels"][0],ui=ui,name=m["name"],summary="Offline"),open(p+'/entry','w'))
PY
"$base/notifyctl" pack -key "$base/test-dev" -dir "$base/submission" -entry "$base/entry" -manifest "$base/manifest" linux-amd64="$base/fixture"
"$base/notifyctl" publish -key "$base/test-root" -dir "$base/browser-catalog" -publisher "$base/test-dev.pub" -id "$id@$version" -submission "$base/submission"
done
done
