#!/usr/bin/env bash
# Build one binary per target. The caller owns the output directory.
set -euo pipefail
out=${1:?usage: bash package.sh OUTPUT_DIR}
mkdir -p "$out"
out=$(cd "$out" && pwd)
cd "$(dirname "$0")"
for pair in darwin/amd64 darwin/arm64 linux/amd64 linux/arm64 windows/amd64 windows/arm64; do
  os=${pair%/*}
  arch=${pair#*/}
  file="tpctl-$os-$arch"
  if [[ "$os" == windows ]]; then file+=.exe; fi
  CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -trimpath -buildvcs=false -ldflags="-s -w" -o "$out/$file" .
done
cd "$out"
files=(tpctl-{darwin,linux}-{amd64,arm64} tpctl-windows-{amd64,arm64}.exe)
if command -v sha256sum >/dev/null; then
  sha256sum "${files[@]}" > SHA256SUMS
else
  shasum -a 256 "${files[@]}" > SHA256SUMS
fi
