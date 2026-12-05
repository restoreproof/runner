# syntax=docker/dockerfile:1
# Runner image for Kubernetes / any container platform. It has no docker
# daemon, so it restores into a database you provide via RESTOREPROOF_TARGET_DSN
# (e.g. a postgres sidecar).
FROM --platform=$BUILDPLATFORM golang:1.24-alpine AS build
ARG VERSION=dev
ARG TARGETOS
ARG TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/restoreproof ./cmd/restoreproof

FROM alpine:3.21
RUN apk add --no-cache ca-certificates postgresql16-client mysql-client \
 && adduser -D -u 10001 restoreproof
COPY --from=build /out/restoreproof /usr/local/bin/restoreproof
USER 10001
WORKDIR /home/restoreproof
ENTRYPOINT ["restoreproof"]
CMD ["drill", "--config", "/etc/restoreproof/restoreproof.yml"]
