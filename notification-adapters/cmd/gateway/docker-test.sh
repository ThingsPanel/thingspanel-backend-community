#!/bin/sh
# Disposable runtime test; never touches existing platform containers.
set -eu
root=$(CDPATH= cd -- "$(dirname "$0")/../.." && pwd)
build=$(mktemp -d)
name="tp-gateway-test-$$"
cleanup() { docker rm -f "$name-manager" "$name-gateway" >/dev/null 2>&1 || true; docker image rm "$name" >/dev/null 2>&1 || true; rm -rf "$build"; }
trap cleanup EXIT INT TERM
arch=$(docker info --format '{{.Architecture}}')
case "$arch" in aarch64) arch=arm64;; x86_64) arch=amd64;; esac
cd "$root"
CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go test -c -o "$build/gateway.test" ./cmd/gateway
cat > "$build/fixture.go" <<'GO'
package main
import("net/http";"os")
func main(){http.HandleFunc("/v1/manifest",func(w http.ResponseWriter,r *http.Request){w.Write([]byte(`{"plugin_id":"example.unknown","plugin_version":"1.0.0","capabilities":{"delivery_receipts":true}}`))});http.HandleFunc("/healthz",func(w http.ResponseWriter,r *http.Request){w.WriteHeader(200)});http.ListenAndServe(os.Getenv("NOTIFICATION_PLUGIN_LISTEN"),nil)}
GO
CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -o "$build/fixture" "$build/fixture.go"
cat > "$build/Dockerfile" <<'DOCKER'
FROM docker:27-cli
COPY gateway.test /gateway.test
COPY fixture /fixture
DOCKER
docker build -t "$name" "$build"
docker pull alpine:3.21
docker run -d --name "$name-gateway" --entrypoint sleep "$name" 300 >/dev/null
docker run --rm --name "$name-manager" -v /var/run/docker.sock:/var/run/docker.sock -e TP_GATEWAY_DOCKER_TEST=1 -e TP_GATEWAY_CONTAINER="$name-gateway" -e TP_MANAGER_CONTAINER="$name-manager" -e TP_PLUGIN_IMAGE=alpine:3.21 --entrypoint /gateway.test "$name" -test.v -test.run TestDockerLifecycle
