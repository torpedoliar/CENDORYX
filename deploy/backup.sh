#!/usr/bin/env bash
# Encrypted backup for Cendoryx MDM production Docker Compose stack.
# Captures PostgreSQL (pg_dump -Fc + pg_restore -l verification), cendoryx_data,
# cendoryx_apk, and encrypted .env (Argon2id + AES-256-GCM via cendoryx-admin).
#
# Usage:
#   deploy/backup.sh [-p <project>] [-f deploy/compose.prod.yml] [--env-file deploy/.env]
#                    [-o deploy/backups] [--passphrase-file <path> | --passphrase-fd <n>]
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib/docker-common.sh
source "$here/lib/docker-common.sh"

compose_file="$here/compose.prod.yml"
env_file="${CENDORYX_ENV_FILE:-$here/.env}"
out_dir="$here/backups"
project_name="${COMPOSE_PROJECT_NAME:-}"
pass_file=""
pass_fd=""

while [ $# -gt 0 ]; do
  case "$1" in
    -p|--project|--project-name) project_name="${2:-}"; shift ;;
    -f|--file) compose_file="${2:-}"; shift ;;
    --env-file) env_file="${2:-}"; shift ;;
    -o|--out-dir) out_dir="${2:-}"; shift ;;
    --passphrase|--passphrase=*)
      cdx_die "--passphrase in argv is rejected; use --passphrase-file, --passphrase-fd, or CENDORYX_BACKUP_PASSPHRASE" ;;
    --passphrase-file) pass_file="${2:-}"; shift ;;
    --passphrase-file=*) pass_file="${1#--passphrase-file=}" ;;
    --passphrase-fd) pass_fd="${2:-}"; shift ;;
    --passphrase-fd=*) pass_fd="${1#--passphrase-fd=}" ;;
    -h|--help) sed -n '2,8p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    -*) cdx_die "unknown flag: $1" ;;
    *) out_dir="$1" ;;
  esac
  shift
done

cdx_check_secret_file_perms "$env_file" "env file"
[ -f "$compose_file" ] || cdx_die "compose file not found: $compose_file"

if [ -z "$project_name" ]; then
  project_name="$(cdx_read_env_var "$env_file" "COMPOSE_PROJECT_NAME")"
fi

api_image="$(cdx_read_env_var "$env_file" "CENDORYX_API_IMAGE")"
[ -n "$api_image" ] || cdx_die "CENDORYX_API_IMAGE is not set in $env_file"

compose_base=(docker compose --env-file "$(cdx_host_path "$env_file")" -f "$(cdx_host_path "$compose_file")")
if [ -n "$project_name" ]; then
  compose_base+=(-p "$project_name")
fi

mkdir -p "$out_dir"
tmp="$(mktemp -d)"
cleanup() {
  rm -rf "$tmp"
  unset CENDORYX_BACKUP_PASSPHRASE 2>/dev/null || true
}
trap cleanup EXIT
chmod 0700 "$tmp"

pass_tmp="$tmp/.pass"
cdx_resolve_passphrase "encrypt MDM backup (.env.enc)" "$pass_file" "$pass_fd" "$pass_tmp" 1

stamp="$(date -u +%Y%m%dT%H%M%SZ)"
dump_in_pg="/tmp/cdx-bk-${stamp}.dump"

cdx_say "Dumping and verifying PostgreSQL database (pg_dump -Fc + pg_restore -l)"
"${compose_base[@]}" exec -T postgres pg_dump -U cendoryx_migrator -d cendoryx -Fc -f "$dump_in_pg"
"${compose_base[@]}" exec -T postgres pg_restore -l "$dump_in_pg" >/dev/null || cdx_die "pg_restore -l verification failed"
"${compose_base[@]}" cp "postgres:${dump_in_pg}" "$(cdx_host_path "$tmp/db.dump")"
"${compose_base[@]}" exec -T postgres rm -f "$dump_in_pg"

data_vol="$(cdx_resolve_service_volume "mdm" api /var/lib/cendoryx/data "${compose_base[@]}")"
apk_vol="$(cdx_resolve_service_volume "mdm" api /var/lib/cendoryx/apk "${compose_base[@]}")"

cdx_say "Archiving cendoryx_data volume ($data_vol)"
docker run --rm --user 0:0 -v "${data_vol}:/src:ro" --entrypoint sh "$api_image" \
  -c 'tar -C /src --exclude=./backups --exclude=./setup-code.txt -czf - .' > "$tmp/cendoryx_data.tar.gz"

cdx_say "Archiving cendoryx_apk volume ($apk_vol)"
docker run --rm --user 0:0 -v "${apk_vol}:/src:ro" --entrypoint sh "$api_image" \
  -c 'tar -C /src -czf - .' > "$tmp/cendoryx_apk.tar.gz"

cdx_say "Encrypting $env_file with Argon2id + AES-256-GCM (cendoryx-admin)"
(
  export CENDORYX_BACKUP_PASSPHRASE
  CENDORYX_BACKUP_PASSPHRASE="$(cat "$pass_tmp")"
  docker run --rm -i -e CENDORYX_BACKUP_PASSPHRASE "$api_image" \
    cendoryx-admin encrypt-bootstrap - - < "$env_file" > "$tmp/.env.enc"
)
[ -s "$tmp/.env.enc" ] || cdx_die "encrypted .env.enc is empty"

bundle_files=(db.dump .env.enc cendoryx_data.tar.gz cendoryx_apk.tar.gz)
tls_dir="$(dirname "$compose_file")/tls"
if [ -d "$tls_dir" ]; then
  cdx_say "Encrypting optional static TLS directory ($tls_dir)"
  tar -C "$tls_dir" -czf "$tmp/tls.tar.gz" .
  (
    export CENDORYX_BACKUP_PASSPHRASE
    CENDORYX_BACKUP_PASSPHRASE="$(cat "$pass_tmp")"
    docker run --rm -i -e CENDORYX_BACKUP_PASSPHRASE "$api_image" \
      cendoryx-admin encrypt-bootstrap - - < "$tmp/tls.tar.gz" > "$tmp/tls.tar.gz.enc"
  )
  rm -f "$tmp/tls.tar.gz"
  bundle_files+=(tls.tar.gz.enc)
fi

rm -f "$pass_tmp"

out_file="$out_dir/cendoryx-docker-$stamp.tar.gz"
out_tmp="$(mktemp "$out_dir/.cdx-bk.XXXXXX")"
chmod 0600 "$out_tmp"
tar -C "$tmp" -czf "$out_tmp" "${bundle_files[@]}"
chmod 0600 "$out_tmp"
mv -f "$out_tmp" "$out_file"

cdx_say "Encrypted backup written: $out_file ($(wc -c < "$out_file" | tr -d '[:space:]') bytes)"
