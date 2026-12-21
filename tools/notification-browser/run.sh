#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")"
[[ "${SCENARIO:-}" == fresh || "${SCENARIO:-}" == upgrade ]]
if [[ "$SCENARIO" == upgrade ]]; then
 (cd ../../encore-api; CGO_ENABLED=0 go build -mod=readonly -tags notification_standalone -o ../tools/notification-browser/cutover ./cmd/notification-cutover)
fi
mkdir -p browser-catalog
python3 prepareqa.py
(cd ../../notification-adapters; go build -o ../tools/notification-browser/notifyctl ./cmd/notifyctl)
./notifyctl keygen -key test-dev
./notifyctl keygen -key test-root
cp test-root.pub browser-catalog/root.pub
bash browser-pack.sh qa148
python3 -m pip install --quiet requests playwright
python3 -m playwright install chromium --only-shell
pull() {
 docker image inspect "$1" >/dev/null 2>&1 && return 0
 if [[ "$1" == *thingspanel-*:v1.4.* ]]; then
   local ref=${1#registry.cn-hangzhou.aliyuncs.com/}
   if docker pull "ghcr.io/$ref" && docker tag "ghcr.io/$ref" "$1"; then return;fi
 fi
 docker pull "$1" || {
   local image=${1#registry.cn-hangzhou.aliyuncs.com/}
   docker pull "ghcr.io/$image" && docker tag "ghcr.io/$image" "$1" || { docker pull "$image" && docker tag "$image" "$1"; }
 }
}
start(){
 local instance=$1
 local root="$PWD/$instance"
 local migrate=false
 if [[ "$instance" == upgrade && "$2" == proposed ]]; then
   migrate=true
   (cd "$root"; sudo docker compose stop)
 fi
 mkdir -p "$root"
 sudo cp -a "../../$2/." "$root/"
 sed "s/1648/$3/g;s/236.80/236.$4/g" "$5.yml" > "$root/qa.yml"
 (
 cd "$root"
 if [ ! -f .env ]; then
  cat >.env <<ENV
COMPOSE_PROJECT_NAME=tp-generic-$instance
COMPOSE_FILE=docker-compose.yml:qa.yml
TP_THINGSVIS_SERVER_CONTAINER=tp-generic-$instance-vis
TP_THINGSVIS_STUDIO_CONTAINER=tp-generic-$instance-studio
TP_AGENT_RUN_MOUNT=agent_run
ENV
 fi
 sudo python3 -B config/native/prepare.py
 for image in $(sudo docker compose config --images | sort -u); do pull "$image";done
 sudo python3 -B config/native/prepare.py --bootstrap --refresh-devices
 if [[ "$migrate" == true ]]; then
   sudo python3 -B ../upgrade-policy.py
 fi
 sudo docker compose up -d --pull never --wait --wait-timeout 300 || { sudo docker compose ps -a; exit 1; }
 sudo python3 -B config/native/prepare.py --verify
 )
}
exercise(){
 local d="$1-$2"
 TP_QA_ONLY_IDENTITIES=1 python3 "$d/setup.py"
 python3 browser.py "$d" install
 TP_QA_UI_ACCOUNT_READY=1 python3 "$d/setup.py"
 for phase in seed policy rise clear;do
   if [[ "$d" == upgrade-wecom && "$phase" == policy ]]; then
     TP_QA_SEED_PREVIOUS=1 python3 "$d/run-hydro.py" "$phase"
   else
     python3 "$d/run-hydro.py" "$phase"
   fi
 done
 python3 browser.py "$d" records
 if [ "$2" = generic ]; then
   test "$(docker ps -q --filter label=io.thingspanel.notification.instance | wc -l)" -eq 1
   docker logs "$(docker ps -q --filter label=io.thingspanel.notification.instance)" 2>&1 | grep SIMULATED_INBOX > "$d/inbox.log"
   test "$(wc -l < "$d/inbox.log")" -eq 2
   echo "Offline inbox received two messages"
 fi
}
if [ "$SCENARIO" = upgrade ];then
 start upgrade previous 1649 81 upgrade
 exercise upgrade wecom
 start upgrade proposed 1649 81 fresh
 python3 browser.py upgrade-wecom verify
 python3 upgrade-wecom/run-hydro.py rise-again
 python3 upgrade-wecom/run-hydro.py clear-again
 exercise upgrade generic
else
 start fresh proposed 1648 80 fresh
 exercise fresh generic
fi
