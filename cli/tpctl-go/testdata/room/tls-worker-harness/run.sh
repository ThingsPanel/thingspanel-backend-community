#!/bin/bash
set -euo pipefail
src=$(cd "$(dirname "$0")" && pwd)
repo=${1:?provide community backend checkout}
target=${2:?provide new artifact folder}
mkdir -m 700 "$target"
git -C "$repo" archive dec6f569002c7df2b27c3fdf2410416978efc5be encore-api pkg/relational notification-adapters/sdk notification-adapters/smtp | tar xf - -C "$target"
cd "$target/encore-api"
mkdir -p notification-adapters/{sdk,smtp}
for f in ../notification-adapters/sdk/*.go;do case $f in *_test.go) continue;;esac;cp "$f" notification-adapters/sdk/;done
cp ../notification-adapters/smtp/provider.go notification-adapters/smtp/
sed 's/if mode == "reject-recipient" {/if mode == "retry-once" \&\& f.connections.Load() == 1 { _ = send("451 temporary local failure"); return };if mode == "reject-recipient" {/' ../notification-adapters/smtp/provider_test.go >notification-adapters/smtp/fixture.go
cat "$src/room_sender.inc" >> notification-adapters/smtp/fixture.go
cp "$src/room_tls_test.go" automation/
cp "$src/room_fixture.go" l3-core/notification/
cat l3-core/notification/migrations/*.up.sql > automation/migrations/17_room_notifications.up.sql
export GOMAXPROCS=2 GOFLAGS=-p=2
encore test ./automation -run '^TestModbusRoomTLS$' -count=1 -v | tee ../tls.log
