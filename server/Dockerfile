# syntax=docker/dockerfile:1
# Production images for Cendoryx MDM and Cendoryx License Server (ADR 0027).
# Build context is server/:  docker build -t cendoryx-api server

# Base images are pinned by digest so a rebuild produces the tested image, not whatever
# the tag points to that day. To upgrade: docker buildx imagetools inspect <tag>, rebuild,
# run the tests, then replace the digest (and the tag next to it for readability).
FROM golang:1.26-alpine@sha256:ecb67f987aa1a57794c91d19ade7ae0209f2f0f5496aaef9e6ae85ddf92d02ab AS build
WORKDIR /src
ARG VERSION=dev
ARG RELEASE_KEYS=
ARG LICENSE_KEYS=
ARG ALLOW_DEV_WITHOUT_LICENSE_KEYS=false
RUN set -eu; \
    case "${ALLOW_DEV_WITHOUT_LICENSE_KEYS}" in \
      true|false) ;; \
      *) echo "error: ALLOW_DEV_WITHOUT_LICENSE_KEYS must be true or false" >&2; exit 1 ;; \
    esac; \
    if [ -z "${LICENSE_KEYS}" ]; then \
      if [ "${ALLOW_DEV_WITHOUT_LICENSE_KEYS}" != "true" ]; then \
        echo "error: LICENSE_KEYS build-arg is required (pass --build-arg ALLOW_DEV_WITHOUT_LICENSE_KEYS=true only for local dev/test builds)" >&2; \
        exit 1; \
      fi; \
      echo "warning: building DEV image without embedded authority license keys (ALLOW_DEV_WITHOUT_LICENSE_KEYS=true)" >&2; \
    else \
      case "${LICENSE_KEYS}" in \
        *[[:space:]]*) echo "error: LICENSE_KEYS must not contain whitespace" >&2; exit 1 ;; \
        ,*|*,|*,,*) echo "error: LICENSE_KEYS contains an empty entry" >&2; exit 1 ;; \
      esac; \
      seen=""; old_ifs="$IFS"; IFS=","; set -f; \
      for entry in ${LICENSE_KEYS}; do \
        case "$entry" in \
          *:*) ;; \
          *) echo "error: invalid LICENSE_KEYS entry '$entry' (expected <key_id>:<base64>)" >&2; exit 1 ;; \
        esac; \
        key_id="${entry%%:*}"; b64="${entry#*:}"; \
        if [ -z "$key_id" ] || [ "${#key_id}" -gt 64 ] || ! printf '%s' "$key_id" | grep -Eq '^[A-Za-z0-9._-]+$'; then \
          echo "error: invalid LICENSE_KEYS key_id '$key_id'" >&2; exit 1; \
        fi; \
        case "$seen" in \
          *"|$key_id|"*) echo "error: duplicate LICENSE_KEYS key_id '$key_id'" >&2; exit 1 ;; \
        esac; \
        seen="${seen}|${key_id}|"; \
        if [ -z "$b64" ] || ! printf '%s' "$b64" | grep -Eq '^[A-Za-z0-9+/=]+$'; then \
          echo "error: invalid base64 for LICENSE_KEYS key '$key_id'" >&2; exit 1; \
        fi; \
        tmp_raw=$(mktemp); \
        if ! printf '%s' "$b64" | base64 -d >"$tmp_raw" 2>/dev/null; then \
          rm -f "$tmp_raw"; echo "error: invalid base64 for LICENSE_KEYS key '$key_id'" >&2; exit 1; \
        fi; \
        raw_len=$(wc -c <"$tmp_raw" | tr -d '[:space:]'); \
        re_b64=$(base64 <"$tmp_raw" | tr -d '\r\n'); \
        rm -f "$tmp_raw"; \
        if [ "$raw_len" != "32" ] || [ "$re_b64" != "$b64" ]; then \
          echo "error: LICENSE_KEYS key '$key_id' must be canonical base64 for 32-byte Ed25519 key (got $raw_len bytes)" >&2; exit 1; \
        fi; \
      done; \
      set +f; IFS="$old_ifs"; \
    fi
# Dependencies first so the module cache survives source-only changes.
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
# Static, reproducible binaries: no cgo, no local paths, no debug tables.
ENV CGO_ENABLED=0 GOOS=linux
RUN ldflags="-s -w -X github.com/cendoryx/cendoryx/server/internal/buildinfo.Version=${VERSION}"; \
    if [ -n "${LICENSE_KEYS}" ]; then ldflags="${ldflags} -X github.com/cendoryx/cendoryx/server/internal/license.EmbeddedAuthorityKeys=${LICENSE_KEYS}"; fi; \
    if [ -n "${RELEASE_KEYS}" ]; then ldflags="${ldflags} -X github.com/cendoryx/cendoryx/server/internal/release.EmbeddedReleaseKeys=${RELEASE_KEYS}"; fi; \
    go build -buildvcs=false -trimpath -ldflags="${ldflags}" -o /out/cendoryx ./cmd/cendoryx && \
    go build -buildvcs=false -trimpath -ldflags="${ldflags}" -o /out/cendoryx-admin ./cmd/admin && \
    go build -buildvcs=false -trimpath -ldflags="${ldflags}" -o /out/cendoryx-updater ./cmd/updater && \
    go build -buildvcs=false -trimpath -ldflags="${ldflags}" -o /out/cendoryx-license-server ./cmd/central

# One-shot migration image for MDM: embeds SQL migrations, app-role.sql, and migrate.sh.
FROM postgres:16@sha256:1beaa3084eee2676f20a9cd9928f0bf2c5bf674f8e49f81017912183d377c61c AS migrate
COPY migrations /cendoryx/migrations
COPY dev/app-role.sql /cendoryx/app-role.sql
COPY --from=deploy migrate.sh /cendoryx/migrate.sh
ENTRYPOINT ["bash", "/cendoryx/migrate.sh"]

# One-shot migration image for License Server: embeds migrations-central, role SQL, and migrate-central.sh.
FROM postgres:16@sha256:1beaa3084eee2676f20a9cd9928f0bf2c5bf674f8e49f81017912183d377c61c AS migrate-central
COPY migrations-central /cendoryx/migrations-central
COPY --from=deploy license-server-role.sql /cendoryx/license-server-role.sql
COPY --from=deploy migrate-central.sh /cendoryx/migrate-central.sh
ENTRYPOINT ["bash", "/cendoryx/migrate-central.sh"]

# Non-production/release-compatibility updater stage (never mounted in compose.prod.yml).
FROM alpine:3.22@sha256:49340b346798875b5592e5d420241f2f9cfba5f47e62ebb1446a1b34734e898f AS updater
RUN apk add --no-cache ca-certificates tzdata docker-cli docker-cli-compose postgresql16-client \
 && addgroup -S -g 10001 cendoryx \
 && adduser -S -D -H -u 10001 -G cendoryx -s /sbin/nologin cendoryx \
 && mkdir -p /var/lib/cendoryx-updater /var/lib/cendoryx/apk \
 && chown -R 10001:10001 /var/lib/cendoryx-updater /var/lib/cendoryx
COPY --from=build /out/cendoryx-updater /usr/local/bin/cendoryx-updater
USER 10001:10001
CMD ["cendoryx-updater"]

# Production Cendoryx License Server image (separate stack from MDM).
FROM alpine:3.22@sha256:49340b346798875b5592e5d420241f2f9cfba5f47e62ebb1446a1b34734e898f AS license-server
# postgresql16-client provides pg_dump for the in-app backup; keep it on the database's major.
RUN apk add --no-cache ca-certificates tzdata postgresql16-client \
 && addgroup -S -g 10001 cendoryx \
 && adduser -S -D -H -u 10001 -G cendoryx -s /sbin/nologin cendoryx \
 && mkdir -p /var/lib/cendoryx-license-server \
 && chown -R 10001:10001 /var/lib/cendoryx-license-server
COPY --from=build /out/cendoryx-license-server /usr/local/bin/cendoryx-license-server
USER 10001:10001
ENV CENDORYX_CENTRAL_LISTEN_ADDR=0.0.0.0:18800 \
    CENDORYX_CENTRAL_DATA_DIR=/var/lib/cendoryx-license-server
EXPOSE 18800
HEALTHCHECK --interval=15s --timeout=3s --start-period=10s --retries=3 \
  CMD wget -q -O /dev/null http://127.0.0.1:18800/readyz || exit 1
CMD ["cendoryx-license-server"]

# Alpine instead of distroless: busybox wget gives the container a /readyz probe
# without adding a health subcommand to the binary. Nothing else is installed.
# Kept last so `docker build server` without --target still produces the API image.
FROM alpine:3.22@sha256:49340b346798875b5592e5d420241f2f9cfba5f47e62ebb1446a1b34734e898f AS api
# postgresql16-client provides pg_dump, which the in-app backup runs directly.
RUN apk add --no-cache ca-certificates tzdata postgresql16-client \
 && addgroup -S -g 10001 cendoryx \
 && adduser -S -D -H -u 10001 -G cendoryx -s /sbin/nologin cendoryx
COPY --from=build /out/cendoryx /out/cendoryx-admin /usr/local/bin/
# Persistent data (setup-code.txt, ManagedPKI, agent provisioning APK) and app catalog storage.
# Named volumes mounted here inherit 10001:10001 ownership on first use despite read_only rootfs.
RUN mkdir -p /var/lib/cendoryx/data /var/lib/cendoryx/apk && chown -R 10001:10001 /var/lib/cendoryx
USER 10001:10001
# The process defaults to 127.0.0.1:8080, unreachable from outside the container.
ENV CENDORYX_LISTEN_ADDR=0.0.0.0:8080
EXPOSE 8080
HEALTHCHECK --interval=15s --timeout=3s --start-period=10s --retries=3 \
  CMD wget -q -O /dev/null http://127.0.0.1:8080/readyz || exit 1
# CMD (not ENTRYPOINT) so the recovery CLI runs from the same image:
#   docker compose run --rm api cendoryx-admin list
CMD ["cendoryx"]
