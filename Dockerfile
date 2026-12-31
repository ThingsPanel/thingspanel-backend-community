# syntax=docker/dockerfile:1
FROM --platform=$BUILDPLATFORM golang:alpine AS builder
WORKDIR /src
COPY . ./
ENV GO111MODULE=on
ENV GOPROXY="https://goproxy.cn,direct"
ARG VERSION=dev
ARG TARGETOS
ARG TARGETARCH

RUN cd notification-adapters && CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath -o /out/notification-smtp ./cmd/smtp && CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath -o /out/notification-unipush ./cmd/unipush && CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath -o /out/notification-legacywebhook ./cmd/legacywebhook
RUN cd notification-adapters && CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath -o /out/notification-installer ./cmd/installer

RUN cd notification-adapters && CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath -o /out/notification-gateway ./cmd/gateway

FROM builder AS legacy-builder
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath -ldflags "-X project/pkg/global.SYSTEM_VERSION=${VERSION}" -o /out/ThingsPanel-Go .

FROM alpine:latest AS runtime
ARG VERSION=dev
LABEL description="ThingsPanel Go Backend"
WORKDIR /go/src/app
RUN apk update && apk add --no-cache tzdata docker-cli ca-certificates
COPY --from=builder /out/notification-smtp /out/notification-unipush /out/notification-legacywebhook /out/notification-installer /out/notification-gateway /usr/local/bin/
COPY notification-adapters/catalog/catalog-root.pub /etc/thingspanel/catalog-root.pub
COPY notification-adapters/cmd/installer/publisher.pub /usr/local/share/notification-publisher.pub
COPY sql ./sql
# The self-hosted installer extracts migrations before starting the services.
COPY encore-api/automation/migrations/*.up.sql ./encore-api/automation/migrations/
COPY encore-api/devicemetadata/migrations/*.up.sql ./encore-api/devicemetadata/migrations/
COPY encore-api/l3-core/notification/migrations/*.up.sql ./encore-api/l3-core/notification/migrations/
COPY encore-api/l3-core/connectorcatalog/migrations/*.up.sql ./encore-api/l3-core/connectorcatalog/migrations/
COPY pkg/global/global.go ./pkg/global/global.go
COPY static ./static
COPY files/iphone-1.png files/iphone-2.png files/logo.png ./files/
COPY configs/conf.yml configs/casbin.conf configs/messages.yaml configs/messages_str.yaml ./configs/
# The installer binds the instance-specific private key read-only.
RUN mkdir -p files/logs configs/rsa_key
EXPOSE 9999
ENTRYPOINT [ "./ThingsPanel-Go" ]

# Release builds supply the verified Encore binaries via a named BuildKit context.
FROM runtime AS community
ARG TARGETARCH
COPY --from=community-binaries /infra.json /etc/thingspanel/community-encore.json
COPY --from=community-binaries --chmod=755 /ThingsPanel-Go-${TARGETARCH} ./ThingsPanel-Go
ENV ENCORE_INFRA_CONFIG_PATH=/etc/thingspanel/community-encore.json \
    ENCORE_LISTEN_ADDR=0.0.0.0:9999
RUN test "$(./ThingsPanel-Go --version)" = "$VERSION"

# Keep plain docker build usable without a local Encore installation.
FROM runtime AS legacy
COPY --from=legacy-builder /out/ThingsPanel-Go ./ThingsPanel-Go
RUN chmod +x ThingsPanel-Go && test "$(./ThingsPanel-Go --version)" = "$VERSION"
