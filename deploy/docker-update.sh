#!/usr/bin/env bash
# Digest-pinned Docker Compose update with pre-update backup and automatic rollback (pilot plan Task 16).
# Usage:
#   ./deploy/docker-update.sh --api-image <repo@sha256:...> [--web-image <repo@sha256:...>] [-f deploy/compose.prod.yml]
set -euo pipefail

COMPOSE_FILE="${CENDORYX_COMPOSE_FILE:-deploy/compose.prod.yml}"
ENV_FILE="${CENDORYX_ENV_FILE:-deploy/.env}"
API_IMAGE=""
WEB_IMAGE=""
HEALTH_URL="${CENDORYX_READY_URL:-http://127.0.0.1:${CENDORYX_API_PORT:-8080}/readyz}"

while [ $# -gt 0 ]; do
  case "$1" in
    --api-image) API_IMAGE="${2:-}"; shift ;;
    --web-image) WEB_IMAGE="${2:-}"; shift ;;
    -f|--file) COMPOSE_FILE="${2:-}"; shift ;;
    --env-file) ENV_FILE="${2:-}"; shift ;;
    --health-url) HEALTH_URL="${2:-}"; shift ;;
    *) echo "unknown flag: $1" >&2; exit 2 ;;
  esac
  shift
done

[ -n "$API_IMAGE" ] || { echo "--api-image <image@sha256:...> is required" >&2; exit 2; }
case "$API_IMAGE" in
  *@sha256:[0-9a-fA-F]*) ;;
  *) echo "API image must be pinned by @sha256 digest: $API_IMAGE" >&2; exit 2 ;;
esac
if [ -n "$WEB_IMAGE" ]; then
  case "$WEB_IMAGE" in
    *@sha256:[0-9a-fA-F]*) ;;
    *) echo "Web image must be pinned by @sha256 digest: $WEB_IMAGE" >&2; exit 2 ;;
  esac
fi

PREV_API_IMAGE="$(docker compose -f "$COMPOSE_FILE" --env-file "$ENV_FILE" images -q api >/dev/null 2>&1 && docker inspect --format='{{index .RepoDigests 0}}' "$(docker compose -f "$COMPOSE_FILE" --env-file "$ENV_FILE" ps -q api | head -1)" 2>/dev/null || true)"

echo "==> Pulling and verifying digest for $API_IMAGE"
docker pull "$API_IMAGE"
GOT_DIGEST="$(docker image inspect --format='{{index .RepoDigests 0}}' "$API_IMAGE" | sed -n 's/.*@\(sha256:[0-9a-fA-F]*\)$/\1/p')"
WANT_DIGEST="${API_IMAGE#*@}"
[ "$GOT_DIGEST" = "$WANT_DIGEST" ] || { echo "digest mismatch: got $GOT_DIGEST want $WANT_DIGEST" >&2; exit 1; }

if [ -n "$WEB_IMAGE" ]; then
  echo "==> Pulling and verifying digest for $WEB_IMAGE"
  docker pull "$WEB_IMAGE"
  GOT_WEB="$(docker image inspect --format='{{index .RepoDigests 0}}' "$WEB_IMAGE" | sed -n 's/.*@\(sha256:[0-9a-fA-F]*\)$/\1/p')"
  WANT_WEB="${WEB_IMAGE#*@}"
  [ "$GOT_WEB" = "$WANT_WEB" ] || { echo "web digest mismatch: got $GOT_WEB want $WANT_WEB" >&2; exit 1; }
fi

echo "==> Pre-update PostgreSQL backup"
TS="$(date -u +%Y%m%dT%H%M%SZ)"
BK_DIR="$(dirname "$COMPOSE_FILE")/backups"
mkdir -p "$BK_DIR"
docker compose -f "$COMPOSE_FILE" --env-file "$ENV_FILE" exec -T postgres pg_dump -Fc -U cendoryx_migrator cendoryx >"$BK_DIR/pre-update-$TS.dump"

set_env_var() {
  local key="$1" val="$2"
  touch "$ENV_FILE"
  if grep -q "^${key}=" "$ENV_FILE"; then
    sed -i "s|^${key}=.*|${key}=${val}|" "$ENV_FILE"
  else
    printf '%s=%s\n' "$key" "$val" >>"$ENV_FILE"
  fi
}

set_env_var CENDORYX_API_IMAGE "$API_IMAGE"
[ -n "$WEB_IMAGE" ] && set_env_var CENDORYX_WEB_IMAGE "$WEB_IMAGE"

echo "==> Applying migrations and restarting containers"
docker compose -f "$COMPOSE_FILE" --env-file "$ENV_FILE" up -d migrate
docker compose -f "$COMPOSE_FILE" --env-file "$ENV_FILE" wait migrate >/dev/null 2>&1 || true
docker compose -f "$COMPOSE_FILE" --env-file "$ENV_FILE" up -d --no-build api web

echo "==> Checking health endpoint: $HEALTH_URL"
for _ in $(seq 1 30); do
  if curl -fsS "$HEALTH_URL" >/dev/null 2>&1; then
    echo "Docker digest update complete: $API_IMAGE"
    exit 0
  fi
  sleep 2
done

echo "Healthcheck failed! Rolling back to previous image: ${PREV_API_IMAGE:-none}" >&2
if [ -n "$PREV_API_IMAGE" ]; then
  set_env_var CENDORYX_API_IMAGE "$PREV_API_IMAGE"
  docker compose -f "$COMPOSE_FILE" --env-file "$ENV_FILE" up -d --no-build api web || true
fi
exit 1
