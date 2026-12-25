#!/usr/bin/env bash
# Run in the backend root on a Linux builder with Docker, Go and Encore.
set -euo pipefail
[[ "$GITHUB_SHA" =~ ^[0-9a-f]{40}$ ]]
go run ./cmd/community-routes
git diff --exit-code -- community-api/community/routes.go
mkdir -p candidate/configs
cp community-api/infra.json candidate/configs/community-encore.json
printf 'package community\n\nconst buildVersion = "dev-%s"\n' "$GITHUB_SHA" > community-api/community/version.go
image="tp-community-api:source-$GITHUB_SHA"
(cd community-api && encore build docker "$image" --services=community --skip-config)
container=$(docker create "$image")
trap 'docker rm "$container" >/dev/null' EXIT
docker cp "$container:/artifacts/0/build/encore_app_out" candidate/ThingsPanel-Go
chmod +x candidate/ThingsPanel-Go
go version -m candidate/ThingsPanel-Go > "$RUNNER_TEMP/backend-build.txt"
grep -q 'dep[[:space:]]*encore.dev[[:space:]]' "$RUNNER_TEMP/backend-build.txt"
if grep -Eq 'github.com/(gin-gonic/gin|swaggo/gin-swagger)' "$RUNNER_TEMP/backend-build.txt"; then exit 1; fi
export ENCORE_INFRA_CONFIG_PATH="$PWD/candidate/configs/community-encore.json"
test "$(candidate/ThingsPanel-Go --version)" = "dev-$GITHUB_SHA"
