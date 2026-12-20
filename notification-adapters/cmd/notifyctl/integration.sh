#!/usr/bin/env bash
# Run on a disposable Docker host. No published ports or real provider calls.
set -euo pipefail
root=$(cd "$(dirname "$0")/../../.." && pwd)
base=$(mktemp -d)
mkdir "$base/run"
prefix=vendor$(openssl rand -hex 6)
name=tp-notify-test-$prefix
cleanup() {
  set +e
  owner=$(docker exec "$name-manager" cat /state/instance-id 2>/dev/null)
  docker rm -fv "$name-manager" "$name-pg" "$name-gateway" >/dev/null 2>&1
  if [[ $owner =~ ^[0-9a-f]{64}$ ]]; then
    label="label=io.thingspanel.notification.instance=$owner"
    for id in $(docker ps -aq --filter "$label"); do docker rm -f "$id"; done
    for id in $(docker network ls -q --filter "$label"); do docker network rm "$id"; done
    for id in $(docker volume ls -q --filter "$label"); do docker volume rm "$id"; done
  fi
  docker volume rm "$name-state" >/dev/null
  rm -rf "$base"
}
trap cleanup EXIT
arch=$(docker info --format '{{.Architecture}}')
case "$arch" in aarch64|arm64) arch=arm64;; x86_64|amd64) arch=amd64;; *) exit 1;; esac
cd "$root/notification-adapters"
go build -o "$base/notifyctl" ./cmd/notifyctl
CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -o "$base/run/gateway" ./cmd/gateway
(cd ../encore-api && CGO_ENABLED=0 GOOS=linux GOARCH=$arch go test -tags notification_standalone -c -o "$base/run/core.test" ./l3-core/notification)
cd "$base/run"
../notifyctl keygen -key ../test-root
../notifyctl keygen -key ../test-dev
cp ../test-root.pub root.pub
../notifyctl renew -key ../test-root -dir catalog
docker volume create "$name-state"
docker run --name "$name-gateway" -d -v "$PWD:/fixture:ro" -v "$name-state:/state:ro" -e TP_GATEWAY_LISTEN=127.0.0.1:45930 -e TP_INSTALL_TEST_LOOPBACK=1 alpine:3.21 /fixture/gateway serve
docker run --name "$name-pg" -d --network "container:$name-gateway" -e POSTGRES_USER=notification_test -e POSTGRES_DB=notification_test -e POSTGRES_HOST_AUTH_METHOD=trust postgres:16-alpine -c port=25543 -c listen_addresses=127.0.0.1
docker run --name "$name-manager" -d -v "$PWD:/fixture:ro" -v "$name-state:/state" -v /var/run/docker.sock:/var/run/docker.sock -e TP_CATALOG_PUBLIC_KEY=/fixture/root.pub -e TP_CATALOG_URL=/fixture/catalog -e TP_GATEWAY_CONTAINER="$name-gateway" -e TP_MANAGER_CONTAINER="$name-manager" -e TP_INSTALL_TEST_LOOPBACK=1 --entrypoint /fixture/gateway docker:27-cli manager
cd "$root/notification-adapters"
for type in robot phone; do
id=$prefix.$type
for version in 1.0.0 1.1.0; do
flags="-X main.id=$id -X main.version=$version"
go run -ldflags "$flags" ./cmd/notifyctl/testdata/simulation.go manifest >"$base/manifest"
CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -ldflags "$flags" -o "$base/fixture" ./cmd/notifyctl/testdata/simulation.go
python3 - "$base" <<'PY'
import json,sys
p=sys.argv[1]
m=json.load(open(p+'/manifest'))
ui={"simulation":{"configField":"mode","equals":"simulate"}}
if m["channels"]==["im"]:ui["recipient"]={"fixed":{"kind":"chat_id","address":"default"}}
json.dump(dict(pluginId=m["plugin_id"],pluginVersion=m["plugin_version"],channel=m["channels"][0],ui=ui,name=m["name"],summary="Offline"),open(p+'/entry','w'))
PY
"$base/notifyctl" pack -key "$base/test-dev" -dir "$base/submission" -entry "$base/entry" -manifest "$base/manifest" linux-$arch="$base/fixture"
"$base/notifyctl" publish -key "$base/test-root" -dir "$base/run/catalog" -publisher "$base/test-dev.pub" -id "$id@$version" -submission "$base/submission"
done
done
for i in {1..90}; do
  if docker exec "$name-pg" pg_isready -h 127.0.0.1 -p 25543 -U notification_test; then break; fi
  sleep 2
done
for type in robot phone; do
  echo "Testing $prefix.$type"
  docker run --rm --network "container:$name-gateway" -v "$base/run:/fixture:ro" -v "$root/encore-api/l3-core/notification/migrations:/migrations:ro" -v "$name-state:/state:ro" -e TP_INSTALL_TEST_LOOPBACK=1 -e TEST_PLUGIN_ID="$prefix.$type" -e GENERIC_LOOPBACK_FIXTURE=1 -e NOTIFICATION_INSTALL_SOCKET=/state/install.sock -e NOTIFICATION_TEST_DSN="postgres://notification_test@127.0.0.1:25543/notification_test?sslmode=disable" alpine:3.21 /fixture/core.test -test.run '^TestSignedGenericWorker$' -test.v
done
