#!/usr/bin/env bash
# Verified encrypted restore for Cendoryx MDM production Docker Compose stack.
# Stops api/web, decrypts & validates archive + pg_restore -l before mutating DB/volumes,
# restores PostgreSQL (--clean --if-exists --exit-on-error), runs migrate, restores
# cendoryx_data & cendoryx_apk owned 10001:10001, starts services, and verifies /readyz.
#
# Usage:
#   deploy/restore.sh <backup.tar.gz> [-p <project>] [-f deploy/compose.prod.yml]
#                     [--env-file deploy/.env] [--api-image <repo@sha256:...>]
#                     [--passphrase-file <path> | --passphrase-fd <n>] [--use-local-env]
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib/docker-common.sh
source "$here/lib/docker-common.sh"

POSTGRES_IMAGE="postgres:16@sha256:1beaa3084eee2676f20a9cd9928f0bf2c5bf674f8e49f81017912183d377c61c"
compose_file="$here/compose.prod.yml"
env_file="${CENDORYX_ENV_FILE:-$here/.env}"
project_name="${COMPOSE_PROJECT_NAME:-}"
api_image="${CENDORYX_API_IMAGE:-}"
pass_file=""
pass_fd=""
use_local_env=0
backup_file=""

while [ $# -gt 0 ]; do
  case "$1" in
    -p|--project|--project-name) project_name="${2:-}"; shift ;;
    -f|--file) compose_file="${2:-}"; shift ;;
    --env-file) env_file="${2:-}"; shift ;;
    --api-image) api_image="${2:-}"; shift ;;
    --use-local-env) use_local_env=1 ;;
    --passphrase|--passphrase=*)
      cdx_die "--passphrase in argv is rejected; use --passphrase-file, --passphrase-fd, or CENDORYX_BACKUP_PASSPHRASE" ;;
    --passphrase-file) pass_file="${2:-}"; shift ;;
    --passphrase-file=*) pass_file="${1#--passphrase-file=}" ;;
    --passphrase-fd) pass_fd="${2:-}"; shift ;;
    --passphrase-fd=*) pass_fd="${1#--passphrase-fd=}" ;;
    -h|--help) sed -n '2,9p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    -*) cdx_die "unknown flag: $1" ;;
    *)
      [ -z "$backup_file" ] || cdx_die "unexpected extra argument: $1"
      backup_file="$1"
      ;;
  esac
  shift
done

[ -n "$backup_file" ] || cdx_die "usage: $0 <backup.tar.gz> [options]"
[ -f "$backup_file" ] && [ ! -L "$backup_file" ] || cdx_die "backup archive not found: $backup_file"
[ -f "$compose_file" ] || cdx_die "compose file not found: $compose_file"

if [ -z "$api_image" ] && [ -f "$env_file" ]; then
  api_image="$(cdx_read_env_var "$env_file" "CENDORYX_API_IMAGE")"
fi
[ -n "$api_image" ] || cdx_die "--api-image (or CENDORYX_API_IMAGE in env/existing .env) is required to run cendoryx-admin decrypt-bootstrap"

tmp="$(mktemp -d)"
cleanup() {
  rm -rf "$tmp"
  unset CENDORYX_BACKUP_PASSPHRASE 2>/dev/null || true
}
trap cleanup EXIT
chmod 0700 "$tmp"

cdx_say "Validating backup archive structure"
cdx_validate_tar_gz_entries "$backup_file"
tar -C "$tmp" -xzf "$backup_file"

[ -f "$tmp/db.dump" ] || cdx_die "invalid backup archive: db.dump missing"
[ -f "$tmp/cendoryx_data.tar.gz" ] && cdx_validate_tar_gz_entries "$tmp/cendoryx_data.tar.gz"
[ -f "$tmp/cendoryx_apk.tar.gz" ] && cdx_validate_tar_gz_entries "$tmp/cendoryx_apk.tar.gz"

if [ -f "$tmp/.env" ] && [ -f "$tmp/.env.enc" ]; then
  cdx_die "ambiguous backup archive: contains both plaintext .env and .env.enc"
fi
if [ -f "$tmp/.env" ]; then
  cdx_die "refusing plaintext .env inside backup archive; encrypted .env.enc is required"
fi

if [ "$use_local_env" -eq 1 ]; then
  cdx_check_secret_file_perms "$env_file" "local env file"
  cp "$env_file" "$tmp/.env.restored"
else
  [ -f "$tmp/.env.enc" ] || cdx_die "encrypted .env.enc missing from backup archive (pass --use-local-env to keep local $env_file)"
  pass_tmp="$tmp/.pass"
  cdx_resolve_passphrase "decrypt backup (.env.enc)" "$pass_file" "$pass_fd" "$pass_tmp" 0
  cdx_say "Decrypting .env.enc via cendoryx-admin"
  (
    export CENDORYX_BACKUP_PASSPHRASE
    CENDORYX_BACKUP_PASSPHRASE="$(cat "$pass_tmp")"
    docker run --rm -i -e CENDORYX_BACKUP_PASSPHRASE "$api_image" \
      cendoryx-admin decrypt-bootstrap - - < "$tmp/.env.enc" > "$tmp/.env.restored"
  )
  if [ -f "$tmp/tls.tar.gz.enc" ]; then
    (
      export CENDORYX_BACKUP_PASSPHRASE
      CENDORYX_BACKUP_PASSPHRASE="$(cat "$pass_tmp")"
      docker run --rm -i -e CENDORYX_BACKUP_PASSPHRASE "$api_image" \
        cendoryx-admin decrypt-bootstrap - - < "$tmp/tls.tar.gz.enc" > "$tmp/tls.tar.gz"
    )
    cdx_validate_tar_gz_entries "$tmp/tls.tar.gz"
  fi
  rm -f "$pass_tmp"
fi

chmod 0600 "$tmp/.env.restored"
cdx_require_env_keys "$tmp/.env.restored" CENDORYX_MASTER_KEY CENDORYX_APP_DB_PASSWORD CENDORYX_MIGRATOR_DB_PASSWORD

cdx_say "Verifying db.dump TOC (pg_restore -l)"
docker run --rm -i --entrypoint pg_restore "$POSTGRES_IMAGE" -l < "$tmp/db.dump" >/dev/null || cdx_die "corrupt db.dump: pg_restore -l failed"

if [ -z "$project_name" ]; then
  project_name="$(cdx_read_env_var "$tmp/.env.restored" "COMPOSE_PROJECT_NAME")"
fi

if [ "$use_local_env" -eq 0 ]; then
  mkdir -p "$(dirname "$env_file")"
  install_tmp="$(mktemp "$(dirname "$env_file")/.cdx-env.XXXXXX")"
  chmod 0600 "$install_tmp"
  tr -d '\r' < "$tmp/.env.restored" > "$install_tmp"
  chmod 0600 "$install_tmp"
  mv -f "$install_tmp" "$env_file"
fi

if [ -f "$tmp/tls.tar.gz" ]; then
  tls_dir="$(dirname "$compose_file")/tls"
  mkdir -p "$tls_dir"
  tar -C "$tls_dir" -xzf "$tmp/tls.tar.gz"
fi

compose_base=(docker compose --env-file "$(cdx_host_path "$env_file")" -f "$(cdx_host_path "$compose_file")")
if [ -n "$project_name" ]; then
  compose_base+=(-p "$project_name")
fi

cdx_say "Stopping api and web services and ensuring postgres is healthy"
"${compose_base[@]}" up -d --no-build postgres
for _ in $(seq 1 30); do
  if "${compose_base[@]}" exec -T postgres pg_isready -U cendoryx_migrator -d cendoryx >/dev/null 2>&1; then
    break
  fi
  sleep 2
done
"${compose_base[@]}" exec -T postgres pg_isready -U cendoryx_migrator -d cendoryx >/dev/null 2>&1 || cdx_die "postgres did not become healthy"
"${compose_base[@]}" stop api web >/dev/null 2>&1 || true

cdx_say "Restoring PostgreSQL database (pg_restore --clean --if-exists --exit-on-error)"
app_pw="$(cdx_read_env_var "$env_file" "CENDORYX_APP_DB_PASSWORD")"
[ -n "$app_pw" ] || cdx_die "CENDORYX_APP_DB_PASSWORD missing in $env_file"
cdx_ensure_pg_runtime_role "cendoryx_app" "$app_pw" "${compose_base[@]}"
"${compose_base[@]}" exec -T postgres psql -v ON_ERROR_STOP=1 -U cendoryx_migrator -d postgres -c \
  "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = 'cendoryx' AND pid <> pg_backend_pid();" >/dev/null
"${compose_base[@]}" exec -T postgres psql -v ON_ERROR_STOP=1 -U cendoryx_migrator -d postgres -c "DROP DATABASE IF EXISTS cendoryx WITH (FORCE);" >/dev/null
"${compose_base[@]}" exec -T postgres psql -v ON_ERROR_STOP=1 -U cendoryx_migrator -d postgres -c "CREATE DATABASE cendoryx;" >/dev/null
"${compose_base[@]}" cp "$(cdx_host_path "$tmp/db.dump")" postgres:/tmp/restore.dump
"${compose_base[@]}" exec -T postgres pg_restore -U cendoryx_migrator -d cendoryx --clean --if-exists --no-owner --exit-on-error /tmp/restore.dump
"${compose_base[@]}" exec -T postgres rm -f /tmp/restore.dump

cdx_say "Running database migrations and syncing runtime role"
"${compose_base[@]}" up --no-build --no-deps --force-recreate --exit-code-from migrate migrate

cdx_say "Restoring cendoryx_data and cendoryx_apk volumes (ownership 10001:10001)"
"${compose_base[@]}" up --no-start --no-build api web >/dev/null
data_vol="$(cdx_resolve_service_volume "mdm" api /var/lib/cendoryx/data "${compose_base[@]}")"
apk_vol="$(cdx_resolve_service_volume "mdm" api /var/lib/cendoryx/apk "${compose_base[@]}")"

if [ -f "$tmp/cendoryx_data.tar.gz" ]; then
  docker run --rm -i --user 0:0 -v "${data_vol}:/target" --entrypoint sh "$api_image" \
    -c 'find /target -mindepth 1 -maxdepth 1 -exec rm -rf {} + && tar -C /target -xzf - && rm -f /target/setup-code.txt && chown -R 10001:10001 /target' \
    < "$tmp/cendoryx_data.tar.gz"
fi
if [ -f "$tmp/cendoryx_apk.tar.gz" ]; then
  docker run --rm -i --user 0:0 -v "${apk_vol}:/target" --entrypoint sh "$api_image" \
    -c 'find /target -mindepth 1 -maxdepth 1 -exec rm -rf {} + && tar -C /target -xzf - && chown -R 10001:10001 /target' \
    < "$tmp/cendoryx_apk.tar.gz"
fi

cdx_say "Starting api and web services"
"${compose_base[@]}" up -d --no-build api web

api_port="$(cdx_read_env_var "$env_file" "CENDORYX_API_PORT")"
web_port="$(cdx_read_env_var "$env_file" "CENDORYX_WEB_PORT")"
api_port="${api_port:-8080}"
web_port="${web_port:-8902}"

cdx_say "Verifying readiness (/readyz on 127.0.0.1:${api_port} and web proxy on 127.0.0.1:${web_port})"
cdx_wait_http_200 "http://127.0.0.1:${api_port}/readyz" 30 2 || cdx_die "api /readyz failed after restore"
cdx_wait_http_200 "http://127.0.0.1:${web_port}/nginx-health" 20 1 || cdx_die "web /nginx-health failed after restore"

cdx_say "Restore completed and verified"
