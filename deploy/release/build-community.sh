#!/usr/bin/env bash
# Run from the tagged backend checkout. Use a fresh directory outside the build context.
set -euo pipefail
version=${1:?release tag required}
out=${2:?output directory required}
[[ "$version" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(\.[0-9]+)?(-[0-9A-Za-z]+([.-][0-9A-Za-z]+)*)?$ ]]
# Encore 1.58.6 loops in WorkspaceRoot when .git is a worktree pointer.
if [[ -f .git ]]; then
  echo "Build from a regular Git checkout with a .git directory (Encore 1.58.6)." >&2
  exit 1
fi
export CGO_ENABLED=0
go run ./cmd/community-routes
git diff --exit-code HEAD -- community-api/community/routes.go
mkdir -p "$out"
python3 - community-api/infra.json "$out/infra.json" <<'PY'
import json, sys
with open(sys.argv[1]) as src:
    infra = json.load(src)
infra["metadata"].update(env_name="community", env_type="production")
with open(sys.argv[2], "w") as dst:
    json.dump(infra, dst, indent=2)
PY
source_file=community-api/community/version.go
original=$(mktemp)
cp "$source_file" "$original"
container=
cleanup() {
  cp "$original" "$source_file"
  rm -f "$original"
  if [[ -n "$container" ]]; then docker rm "$container" >/dev/null; fi
}
trap cleanup EXIT
printf 'package community\n\nconst buildVersion = "%s"\n' "$version" > "$source_file"
for arch in amd64 arm64; do
  image="tp-community-api:$version-$arch"
  (cd community-api && encore build docker "$image" --arch="$arch" --services=community --skip-config)
  container=$(docker create --platform "linux/$arch" "$image")
  binary="$out/ThingsPanel-Go-$arch"
  docker cp "$container:/artifacts/0/build/encore_app_out" "$binary"
  docker rm "$container" >/dev/null
  container=
  chmod +x "$binary"
  metadata=$(go version -m "$binary")
  grep -Eq 'dep[[:space:]]+encore\.dev[[:space:]]' <<< "$metadata"
  grep -Fq "GOARCH=$arch" <<< "$metadata"
  grep -Fq 'GOOS=linux' <<< "$metadata"
  if grep -Eq 'github.com/(gin-gonic/gin|swaggo/gin-swagger)' <<< "$metadata"; then
    echo "Unexpected Gin dependency in $binary" >&2
    exit 1
  fi
done
