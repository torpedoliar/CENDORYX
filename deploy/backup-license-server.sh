#!/usr/bin/env bash
# Encrypted backup for Cendoryx License Server production Docker Compose stack.
# Captures PostgreSQL (pg_dump -Fc + pg_restore -l verification), central_data
# (excluding releases/, data/releases/, backups/, snapshots/, setup-code.txt per PR #37),
# and encrypted .env.license-server (Argon2id + AES-256-GCM via cendoryx-license-server).
#
# Usage:
#   deploy/backup-license-server.sh [-p <project>] [-f deploy/compose.license-server.yml]
#                                   [--env-file deploy/.env.license-server] [-o deploy/backups]
#                                   [--passphrase-file <path> | --passphrase-fd <n>]
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib/docker-common.sh
source "$here/lib/docker-common.sh"

compose_file="$here/compose.license-server.yml"
env_file="${CENDORYX_CENTRAL_ENV_FILE:-$here/.env.license-server}"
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
    -h|--help) sed -n '2,9p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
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

central_image="$(cdx_read_env_var "$env_file" "CENDORYX_CENTRAL_IMAGE")"
[ -n "$central_image" ] || cdx_die "CENDORYX_CENTRAL_IMAGE is not set in $env_file"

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
cdx_resolve_passphrase "encrypt license-server.env.enc" "$pass_file" "$pass_fd" "$pass_tmp" 1

stamp="$(date -u +%Y%m%dT%H%M%SZ)"
dump_in_pg="/tmp/cdx-ls-bk-${stamp}.dump"

cdx_say "Dumping and verifying PostgreSQL database (pg_dump -Fc + pg_restore -l)"
"${compose_base[@]}" exec -T postgres pg_dump -U cendoryx_migrator -d cendoryx_central -Fc -f "$dump_in_pg"
"${compose_base[@]}" exec -T postgres pg_restore -l "$dump_in_pg" >/dev/null || cdx_die "pg_restore -l verification failed"
"${compose_base[@]}" cp "postgres:${dump_in_pg}" "$(cdx_host_path "$tmp/db.dump")"
"${compose_base[@]}" exec -T postgres rm -f "$dump_in_pg"

data_vol="$(cdx_resolve_service_volume "license-server" central /var/lib/cendoryx-license-server "${compose_base[@]}")"

cdx_say "Archiving central_data volume ($data_vol, excluding releases/ and setup-code.txt)"
docker run --rm --user 0:0 -v "${data_vol}:/src:ro" --entrypoint sh "$central_image" \
  -c 'tar -C /src --exclude=./backups --exclude=./snapshots --exclude=./releases --exclude=./data/releases --exclude=./setup-code.txt -czf - .' \
  > "$tmp/data.tar.gz"

cdx_say "Encrypting $env_file with Argon2id + AES-256-GCM (cendoryx-license-server)"
(
  export CENDORYX_BACKUP_PASSPHRASE
  CENDORYX_BACKUP_PASSPHRASE="$(cat "$pass_tmp")"
  docker run --rm -i -e CENDORYX_BACKUP_PASSPHRASE "$central_image" \
    cendoryx-license-server encrypt-bootstrap - - < "$env_file" > "$tmp/license-server.env.enc"
)
[ -s "$tmp/license-server.env.enc" ] || cdx_die "encrypted license-server.env.enc is empty"
rm -f "$pass_tmp"

out_file="$out_dir/cendoryx-license-docker-$stamp.tar.gz"
out_tmp="$(mktemp "$out_dir/.cdx-ls-bk.XXXXXX")"
chmod 0600 "$out_tmp"
tar -C "$tmp" -czf "$out_tmp" db.dump license-server.env.enc data.tar.gz
chmod 0600 "$out_tmp"
mv -f "$out_tmp" "$out_file"

cdx_say "Encrypted License Server backup written: $out_file ($(wc -c < "$out_file" | tr -d '[:space:]') bytes)"
