#!/usr/bin/env bash
# Requires a test installer serving the signed loopback DingTalk fixture.
set -euo pipefail
: "${NOTIFICATION_INSTALL_SOCKET:?Set NOTIFICATION_INSTALL_SOCKET to the isolated test installer}"
[[ -S "$NOTIFICATION_INSTALL_SOCKET" && "${DINGTALK_LOOPBACK_FIXTURE:-}" == 1 ]] || { echo "Test-only DingTalk installer required" >&2; exit 1; }
root=$(cd "$(dirname "$0")/.." && pwd)
tmp=$(mktemp -d /tmp/notification-kit.XXXXXXXX)
cleanup() {
  if [[ -f "$tmp/db/postmaster.pid" ]]; then
    pg_ctl -D "$tmp/db" -m fast stop || return
  fi
  find "$tmp" -depth -delete
}
trap cleanup EXIT
port=$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1])')
initdb -D "$tmp/db" -U notification_test -A trust -E UTF8 --locale=C >/dev/null
pg_ctl -D "$tmp/db" -l "$tmp/db.log" -o "-h 127.0.0.1 -k $tmp -p $port" start
createdb -h 127.0.0.1 -p "$port" -U notification_test notification_test
cd "$root/notification-adapters"
go build -o "$tmp/" ./cmd/{smtp,unipush,legacywebhook}
cd "$root/encore-api/l3-core/notification"
# Redirect only this test build's pinned fixture port to the fresh local cluster.
sed "s/25543/$port/g" store_test_helpers_test.go > "$tmp/helpers.go"
python3 -c 'import json,os,sys; print(json.dumps({"Replace":{os.path.abspath("store_test_helpers_test.go"):sys.argv[1]}}))' "$tmp/helpers.go" > "$tmp/overlay.json"
export NOTIFICATION_TEST_DSN="postgres://notification_test@127.0.0.1:$port/notification_test?sslmode=disable"
export NOTIFICATION_BUILTIN_BIN_DIR="$tmp"
go test -tags notification_standalone -overlay "$tmp/overlay.json" . -count=1 -v \
  -run 'Test(DefaultSMTP|BuiltinPlugin|InstalledDing|PluginGrantHTTP)'
