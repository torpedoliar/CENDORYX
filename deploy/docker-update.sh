#!/usr/bin/env bash
# Verified manual Docker Compose upgrade for Cendoryx MDM with pre-update DB snapshot
# and automatic full rollback (API, WEB, MIGRATE image refs + PostgreSQL DB).
#
# Usage:
#   deploy/docker-update.sh --api-image <repo@sha256:...> [--web-image <repo@sha256:...>]
#                           [--migrate-image <repo@sha256:...>] [-p <project>]
#                           [-f deploy/compose.prod.yml] [--env-file deploy/.env]
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib/docker-common.sh
source "$here/lib/docker-common.sh"

compose_file="$here/compose.prod.yml"
env_file="${CENDORYX_ENV_FILE:-$here/.env}"
project_name="${COMPOSE_PROJECT_NAME:-}"
api_image=""
web_image=""
migrate_image=""
health_url="${CENDORYX_READY_URL:-}"
skip_pull=0

while [ $# -gt 0 ]; do
  case "$1" in
    --api-image) api_image="${2:-}"; shift ;;
    --web-image) web_image="${2:-}"; shift ;;
    --migrate-image) migrate_image="${2:-}"; shift ;;
    -p|--project|--project-name) project_name="${2:-}"; shift ;;
    -f|--file) compose_file="${2:-}"; shift ;;
    --env-file) env_file="${2:-}"; shift ;;
    --health-url) health_url="${2:-}"; shift ;;
    --skip-pull) skip_pull=1 ;;
    -h|--help) sed -n '2,8p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) cdx_die "unknown flag: $1" ;;
  esac
  shift
done

cdx_check_secret_file_perms "$env_file" "env file"
[ -f "$compose_file" ] || cdx_die "compose file not found: $compose_file"

[ -n "$api_image" ] || cdx_die "--api-image <image@sha256:...> is required"
cdx_require_digest_ref "$api_image" "CENDORYX_API_IMAGE"
[ -z "$web_image" ] || cdx_require_digest_ref "$web_image" "CENDORYX_WEB_IMAGE"
[ -z "$migrate_image" ] || cdx_require_digest_ref "$migrate_image" "CENDORYX_MIGRATE_IMAGE"

if [ -z "$project_name" ]; then
  project_name="$(cdx_read_env_var "$env_file" "COMPOSE_PROJECT_NAME")"
fi

api_port="$(cdx_read_env_var "$env_file" "CENDORYX_API_PORT")"
web_port="$(cdx_read_env_var "$env_file" "CENDORYX_WEB_PORT")"
api_port="${api_port:-8080}"
web_port="${web_port:-8902}"
[ -n "$health_url" ] || health_url="http://127.0.0.1:${api_port}/readyz"

compose_base=(docker compose --env-file "$(cdx_host_path "$env_file")" -f "$(cdx_host_path "$compose_file")")
if [ -n "$project_name" ]; then
  compose_base+=(-p "$project_name")
fi

prev_api_image="$(cdx_snapshot_service_image "$env_file" CENDORYX_API_IMAGE api "${compose_base[@]}")"
prev_web_image="$(cdx_snapshot_service_image "$env_file" CENDORYX_WEB_IMAGE web "${compose_base[@]}")"
prev_migrate_image="$(cdx_snapshot_service_image "$env_file" CENDORYX_MIGRATE_IMAGE migrate "${compose_base[@]}")"

cdx_verify_local_image_digest "$api_image" "$skip_pull"
[ -z "$web_image" ] || cdx_verify_local_image_digest "$web_image" "$skip_pull"
[ -z "$migrate_image" ] || cdx_verify_local_image_digest "$migrate_image" "$skip_pull"

ts="$(date -u +%Y%m%dT%H%M%SZ)"
bk_dir="$(dirname "$compose_file")/backups"
mkdir -p "$bk_dir"
bk_file="$bk_dir/pre-update-mdm-${ts}.dump"
data_bk_file="$bk_dir/pre-update-mdm-data-${ts}.tar.gz"
apk_bk_file="$bk_dir/pre-update-mdm-apk-${ts}.tar.gz"

tmp="$(mktemp -d)"
chmod 0700 "$tmp"
env_bak="$tmp/.env.pre-update"
(umask 077; cp "$env_file" "$env_bak"; chmod 0600 "$env_bak")
cleanup() {
  rm -rf "$tmp"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
trap 'exit 129' HUP

cdx_say "Taking pre-update PostgreSQL dump ($bk_file)"
cdx_pg_dump_to_file "cendoryx" "$bk_file" "${compose_base[@]}"
chmod 0600 "$bk_file"

data_vol=""
apk_vol=""
has_volume_snapshot=0
if [ -n "$("${compose_base[@]}" ps -a -q api | head -1 || true)" ]; then
  data_vol="$(cdx_resolve_service_volume "mdm" api /var/lib/cendoryx/data "${compose_base[@]}")"
  apk_vol="$(cdx_resolve_service_volume "mdm" api /var/lib/cendoryx/apk "${compose_base[@]}")"
  cdx_say "Taking pre-update volume snapshots ($data_vol, $apk_vol)"
  (umask 077; docker run --rm --user 0:0 -v "${data_vol}:/src:ro" --entrypoint sh "$api_image" \
    -c 'tar -C /src --exclude=./backups --exclude=backups -czf - .' > "$data_bk_file")
  chmod 0600 "$data_bk_file"
  (umask 077; docker run --rm --user 0:0 -v "${apk_vol}:/src:ro" --entrypoint sh "$api_image" \
    -c 'tar -C /src -czf - .' > "$apk_bk_file")
  chmod 0600 "$apk_bk_file"
  has_volume_snapshot=1
else
  cdx_warn "no existing api container found; skipping pre-update data/apk volume snapshot"
fi

rollback() {
  local reason="$1"
  cdx_warn "Upgrade failed ($reason); rolling back images (API, WEB, MIGRATE), PostgreSQL DB, and data volumes"
  "${compose_base[@]}" stop api web >/dev/null 2>&1 || true

  if [ -f "$env_bak" ]; then
    chmod 0600 "$env_bak"
    cp -f "$env_bak" "$env_file"
    chmod 0600 "$env_file"
    rm -f "$env_bak"
  fi
  [ -z "$prev_api_image" ] || cdx_set_env_var "$env_file" CENDORYX_API_IMAGE "$prev_api_image"
  [ -z "$prev_web_image" ] || cdx_set_env_var "$env_file" CENDORYX_WEB_IMAGE "$prev_web_image"
  [ -z "$prev_migrate_image" ] || cdx_set_env_var "$env_file" CENDORYX_MIGRATE_IMAGE "$prev_migrate_image"

  cdx_pg_restore_dump "cendoryx" "$bk_file" "${compose_base[@]}"

  if [ "$has_volume_snapshot" -eq 1 ]; then
    cdx_say "Restoring pre-update cendoryx_data and cendoryx_apk volumes"
    docker run --rm -i --user 0:0 -v "${data_vol}:/target" --entrypoint sh "$api_image" \
      -c 'find /target -mindepth 1 -maxdepth 1 ! -name backups -exec rm -rf {} + && tar -C /target -xzf - && chown -R 10001:10001 /target' \
      < "$data_bk_file"
    docker run --rm -i --user 0:0 -v "${apk_vol}:/target" --entrypoint sh "$api_image" \
      -c 'find /target -mindepth 1 -maxdepth 1 -exec rm -rf {} + && tar -C /target -xzf - && chown -R 10001:10001 /target' \
      < "$apk_bk_file"
  else
    cdx_warn "No pre-update volume snapshot available; verify cendoryx_data/cendoryx_apk consistency manually"
  fi

  "${compose_base[@]}" up --no-build --no-deps --force-recreate --exit-code-from migrate migrate
  "${compose_base[@]}" up -d --no-build api web
  if cdx_wait_http_200 "$health_url" 30 2; then
    cdx_warn "Rollback succeeded; previous stack is healthy again"
  else
    cdx_warn "Rollback containers started but readiness probe ($health_url) did not pass"
  fi
  exit 1
}

cdx_say "Updating pinned image references in $env_file"
cdx_set_env_var "$env_file" CENDORYX_API_IMAGE "$api_image"
[ -z "$web_image" ] || cdx_set_env_var "$env_file" CENDORYX_WEB_IMAGE "$web_image"
[ -z "$migrate_image" ] || cdx_set_env_var "$env_file" CENDORYX_MIGRATE_IMAGE "$migrate_image"

cdx_say "Applying database migrations"
if ! "${compose_base[@]}" up --no-build --no-deps --force-recreate --exit-code-from migrate migrate; then
  rollback "migrate exited non-zero"
fi

cdx_say "Restarting api and web containers"
if ! "${compose_base[@]}" up -d --no-build api web; then
  rollback "docker compose up api web failed"
fi

cdx_say "Checking readiness ($health_url and http://127.0.0.1:${web_port}/nginx-health)"
if ! cdx_wait_http_200 "$health_url" 30 2; then
  rollback "api /readyz check failed"
fi
if ! cdx_wait_http_200 "http://127.0.0.1:${web_port}/nginx-health" 20 1; then
  rollback "web /nginx-health check failed"
fi

rm -f "$env_bak"
cdx_say "MDM production upgrade verified: api=$api_image web=${web_image:-$prev_web_image} migrate=${migrate_image:-$prev_migrate_image}"
