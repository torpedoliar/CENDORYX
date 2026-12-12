#!/usr/bin/env bash
# Verified manual Docker Compose upgrade for Cendoryx License Server with pre-update
# DB dump and automatic full rollback (central + migrate-central image refs + DB).
#
# Usage:
#   deploy/docker-update-license-server.sh --image <repo@sha256:...>
#     [--migrate-image <repo@sha256:...>] [-p <project>]
#     [-f deploy/compose.license-server.yml] [--env-file deploy/.env.license-server]
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib/docker-common.sh
source "$here/lib/docker-common.sh"

compose_file="$here/compose.license-server.yml"
env_file="${CENDORYX_CENTRAL_ENV_FILE:-$here/.env.license-server}"
project_name="${COMPOSE_PROJECT_NAME:-}"
central_image=""
migrate_image=""
health_url="${CENDORYX_CENTRAL_READY_URL:-}"
skip_pull=0

while [ $# -gt 0 ]; do
  case "$1" in
    --image|--central-image) central_image="${2:-}"; shift ;;
    --migrate-image) migrate_image="${2:-}"; shift ;;
    -p|--project|--project-name) project_name="${2:-}"; shift ;;
    -f|--file) compose_file="${2:-}"; shift ;;
    --env-file) env_file="${2:-}"; shift ;;
    --health-url) health_url="${2:-}"; shift ;;
    --skip-pull) skip_pull=1 ;;
    -h|--help) sed -n '2,9p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) cdx_die "unknown flag: $1" ;;
  esac
  shift
done

cdx_check_secret_file_perms "$env_file" "env file"
[ -f "$compose_file" ] || cdx_die "compose file not found: $compose_file"

[ -n "$central_image" ] || cdx_die "--image <image@sha256:...> is required"
cdx_require_digest_ref "$central_image" "CENDORYX_CENTRAL_IMAGE"
[ -z "$migrate_image" ] || cdx_require_digest_ref "$migrate_image" "CENDORYX_CENTRAL_MIGRATE_IMAGE"

if [ -z "$project_name" ]; then
  project_name="$(cdx_read_env_var "$env_file" "COMPOSE_PROJECT_NAME")"
fi

central_port="$(cdx_read_env_var "$env_file" "CENDORYX_CENTRAL_PORT")"
central_port="${central_port:-18800}"
[ -n "$health_url" ] || health_url="http://127.0.0.1:${central_port}/readyz"

compose_base=(docker compose --env-file "$(cdx_host_path "$env_file")" -f "$(cdx_host_path "$compose_file")")
if [ -n "$project_name" ]; then
  compose_base+=(-p "$project_name")
fi

snapshot_service_image() {
  local env_key="$1" svc="$2" ref="" cid=""
  ref="$(cdx_read_env_var "$env_file" "$env_key")"
  if [ -z "$ref" ]; then
    cid="$("${compose_base[@]}" ps -a -q "$svc" | head -1 || true)"
    if [ -n "$cid" ]; then
      ref="$(docker inspect --format '{{.Config.Image}}' "$cid" 2>/dev/null || true)"
    fi
  fi
  printf '%s' "$ref"
}

prev_central_image="$(snapshot_service_image CENDORYX_CENTRAL_IMAGE central)"
prev_migrate_image="$(snapshot_service_image CENDORYX_CENTRAL_MIGRATE_IMAGE migrate-central)"

cdx_verify_local_image_digest "$central_image" "$skip_pull"
[ -z "$migrate_image" ] || cdx_verify_local_image_digest "$migrate_image" "$skip_pull"

ts="$(date -u +%Y%m%dT%H%M%SZ)"
bk_dir="$(dirname "$compose_file")/backups"
mkdir -p "$bk_dir"
bk_file="$bk_dir/pre-update-ls-${ts}.dump"
env_bak="$bk_dir/.env.ls.pre-update-${ts}"

(umask 077; cp "$env_file" "$env_bak"; chmod 0600 "$env_bak")
cleanup() {
  rm -f "$env_bak"
}
trap cleanup EXIT

cdx_say "Taking pre-update PostgreSQL dump ($bk_file)"
dump_in_pg="/tmp/cdx-ls-preupdate-${ts}.dump"
"${compose_base[@]}" exec -T postgres pg_dump -U cendoryx_migrator -d cendoryx_central -Fc -f "$dump_in_pg"
"${compose_base[@]}" exec -T postgres pg_restore -l "$dump_in_pg" >/dev/null || cdx_die "pre-update pg_restore -l verification failed"
"${compose_base[@]}" cp "postgres:${dump_in_pg}" "$(cdx_host_path "$bk_file")"
"${compose_base[@]}" exec -T postgres rm -f "$dump_in_pg"
chmod 0600 "$bk_file"

rollback() {
  local reason="$1"
  cdx_warn "License Server upgrade failed ($reason); rolling back images and PostgreSQL DB"
  "${compose_base[@]}" stop central >/dev/null 2>&1 || true

  chmod 0600 "$env_bak"
  cp -f "$env_bak" "$env_file"
  chmod 0600 "$env_file"
  [ -z "$prev_central_image" ] || cdx_set_env_var "$env_file" CENDORYX_CENTRAL_IMAGE "$prev_central_image"
  [ -z "$prev_migrate_image" ] || cdx_set_env_var "$env_file" CENDORYX_CENTRAL_MIGRATE_IMAGE "$prev_migrate_image"

  "${compose_base[@]}" exec -T postgres psql -v ON_ERROR_STOP=1 -U cendoryx_migrator -d postgres -c \
    "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = 'cendoryx_central' AND pid <> pg_backend_pid();" >/dev/null || true
  "${compose_base[@]}" exec -T postgres psql -v ON_ERROR_STOP=1 -U cendoryx_migrator -d postgres -c "DROP DATABASE IF EXISTS cendoryx_central WITH (FORCE);" >/dev/null
  "${compose_base[@]}" exec -T postgres psql -v ON_ERROR_STOP=1 -U cendoryx_migrator -d postgres -c "CREATE DATABASE cendoryx_central;" >/dev/null
  "${compose_base[@]}" cp "$(cdx_host_path "$bk_file")" postgres:/tmp/rollback.dump
  "${compose_base[@]}" exec -T postgres pg_restore -U cendoryx_migrator -d cendoryx_central --clean --if-exists --no-owner --exit-on-error /tmp/rollback.dump
  "${compose_base[@]}" exec -T postgres rm -f /tmp/rollback.dump

  "${compose_base[@]}" up --no-build --no-deps --force-recreate --exit-code-from migrate-central migrate-central
  "${compose_base[@]}" up -d --no-build central
  if cdx_wait_http_200 "$health_url" 30 2; then
    cdx_warn "Rollback succeeded; previous License Server stack is healthy again"
  else
    cdx_warn "Rollback containers started but readiness probe ($health_url) did not pass"
  fi
  exit 1
}

cdx_say "Updating pinned image references in $env_file"
cdx_set_env_var "$env_file" CENDORYX_CENTRAL_IMAGE "$central_image"
[ -z "$migrate_image" ] || cdx_set_env_var "$env_file" CENDORYX_CENTRAL_MIGRATE_IMAGE "$migrate_image"

cdx_say "Applying database migrations (migrate-central)"
if ! "${compose_base[@]}" up --no-build --no-deps --force-recreate --exit-code-from migrate-central migrate-central; then
  rollback "migrate-central exited non-zero"
fi

cdx_say "Restarting central container"
if ! "${compose_base[@]}" up -d --no-build central; then
  rollback "docker compose up central failed"
fi

cdx_say "Checking readiness ($health_url)"
if ! cdx_wait_http_200 "$health_url" 30 2; then
  rollback "central /readyz check failed"
fi

cdx_say "License Server production upgrade verified: central=$central_image migrate-central=${migrate_image:-$prev_migrate_image}"
