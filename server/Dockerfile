# syntax=docker/dockerfile:1
# Production image for the Cendoryx API (ADR 0027).
# Build context is server/:  docker build -t cendoryx-api server

# Base images are pinned by digest so a rebuild produces the tested image, not whatever
# the tag points to that day. To upgrade: docker buildx imagetools inspect <tag>, rebuild,
# run the tests, then replace the digest (and the tag next to it for readability).
FROM golang:1.26-alpine@sha256:ecb67f987aa1a57794c91d19ade7ae0209f2f0f5496aaef9e6ae85ddf92d02ab AS build
WORKDIR /src
# Dependencies first so the module cache survives source-only changes.
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
# Static, reproducible binaries: no cgo, no local paths, no debug tables.
ENV CGO_ENABLED=0 GOOS=linux
RUN go build -trimpath -ldflags="-s -w" -o /out/cendoryx ./cmd/cendoryx \
 && go build -trimpath -ldflags="-s -w" -o /out/cendoryx-admin ./cmd/admin

# Alpine instead of distroless: busybox wget gives the container a /healthz probe
# without adding a health subcommand to the binary. Nothing else is installed.
FROM alpine:3.22@sha256:49340b346798875b5592e5d420241f2f9cfba5f47e62ebb1446a1b34734e898f
RUN apk add --no-cache ca-certificates tzdata \
 && addgroup -S -g 10001 cendoryx \
 && adduser -S -D -H -u 10001 -G cendoryx -s /sbin/nologin cendoryx
COPY --from=build /out/cendoryx /out/cendoryx-admin /usr/local/bin/
# App catalog storage (Fase 2). A named volume mounted here inherits this ownership on
# first use, so the non-root process can write despite the read-only root filesystem.
RUN mkdir -p /var/lib/cendoryx/apk && chown -R 10001:10001 /var/lib/cendoryx
USER 10001:10001
# The process defaults to 127.0.0.1:8080, unreachable from outside the container.
ENV CENDORYX_LISTEN_ADDR=0.0.0.0:8080
EXPOSE 8080
HEALTHCHECK --interval=15s --timeout=3s --start-period=10s --retries=3 \
  CMD wget -q -O /dev/null http://127.0.0.1:8080/healthz || exit 1
# CMD (not ENTRYPOINT) so the recovery CLI runs from the same image:
#   docker compose run --rm api cendoryx-admin list
CMD ["cendoryx"]
