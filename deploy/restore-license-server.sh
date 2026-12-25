#!/usr/bin/env bash
# Verified encrypted restore for Cendoryx License Server production Docker Compose stack.
# Validates archive & pg_restore -l before mutating DB/volumes, decrypts .env.license-server.enc,
# restores PostgreSQL (--clean --if-exists --exit-on-error), runs migrate-central, restores
# central_data (preserving active releases/ & data/releases/ on disk and stripping any
# releases/ or setup-code.txt from archive per PR #37, owned 10001:10001), optionally applies
# --recovery-pack, starts central, and verifies /readyz.
#
# Usage:
#   deploy/restore-license-server.sh <backup.tar.gz|backup.zip> [-p <project>]
#     [-f deploy/compose.license-server.yml] [--env-file deploy/.env.license-server]
#     [--image <repo@sha256:...>] [--passphrase-file <path> | --passphrase-fd <n>]
#     [--recovery-pack <file> [--recovery-passphrase-file <path> | --recovery-passphrase-fd <n>]]
#     [--use-local-env]
# A .zip made from the dashboard holds only the database, so it needs --use-local-env
# (releases and settings files stay as they are on this host).
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib/docker-common.sh
source "$here/lib/docker-common.sh"

POSTGRES_IMAGE="postgres:16@sha256:1beaa3084eee2676f20a9cd9928f0bf2c5bf674f8e49f81017912183d377c61c"
compose_file="$here/compose.license-server.yml"
env_file="${CENDORYX_CENTRAL_ENV_FILE:-$here/.env.license-server}"
project_name="${COMPOSE_PROJECT_NAME:-}"
central_image="${CENDORYX_CENTRAL_IMAGE:-}"
pass_file=""
pass_fd=""
recovery_pack=""
rec_pass_file=""
rec_pass_fd=""
use_local_env=0
backup_file=""

while [ $# -gt 0 ]; do
  case "$1" in
    -p|--project|--project-name) project_name="${2:-}"; shift ;;
    -f|--file) compose_file="${2:-}"; shift ;;
    --env-file) env_file="${2:-}"; shift ;;
    --image|--central-image) central_image="${2:-}"; shift ;;
    --use-local-env) use_local_env=1 ;;
    --passphrase|--passphrase=*)
      cdx_die "--passphrase in argv is rejected; use --passphrase-file, --passphrase-fd, or CENDORYX_BACKUP_PASSPHRASE" ;;
    --passphrase-file) pass_file="${2:-}"; shift ;;
    --passphrase-file=*) pass_file="${1#--passphrase-file=}" ;;
    --passphrase-fd) pass_fd="${2:-}"; shift ;;
    --passphrase-fd=*) pass_fd="${1#--passphrase-fd=}" ;;
    --recovery-pack) recovery_pack="${2:-}"; shift ;;
    --recovery-pack=*) recovery_pack="${1#--recovery-pack=}" ;;
    --recovery-passphrase|--recovery-passphrase=*)
      cdx_die "--recovery-passphrase in argv is rejected; use --recovery-passphrase-file or --recovery-passphrase-fd" ;;
    --recovery-passphrase-file) rec_pass_file="${2:-}"; shift ;;
    --recovery-passphrase-file=*) rec_pass_file="${1#--recovery-passphrase-file=}" ;;
    --recovery-passphrase-fd) rec_pass_fd="${2:-}"; shift ;;
    --recovery-passphrase-fd=*) rec_pass_fd="${1#--recovery-passphrase-fd=}" ;;
    -h|--help) sed -n '2,13p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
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

if [ -z "$central_image" ] && [ -f "$env_file" ]; then
  central_image="$(cdx_read_env_var "$env_file" "CENDORYX_CENTRAL_IMAGE")"
fi
[ -n "$central_image" ] || cdx_die "--image (or CENDORYX_CENTRAL_IMAGE in env/existing .env.license-server) is required"
cdx_require_digest_ref "$central_image" "CENDORYX_CENTRAL_IMAGE"

tmp="$(mktemp -d)"
chmod 0700 "$tmp"

rollback_needed=0
db_mutated=0
db_had_snapshot=0
had_active_env=0
stopped_services=()
compose_active=()
compose_staging=()
compose_ops=()

cleanup() {
  local rc=$?
  if [ "$rollback_needed" -eq 1 ]; then
    if [ "$db_mutated" -eq 1 ] && [ "$db_had_snapshot" -eq 1 ] && [ -f "$tmp/pre-restore.dump" ]; then
      cdx_warn "License Server restore failed before commit; rolling back PostgreSQL database"
      cdx_pg_restore_dump "cendoryx_central" "$tmp/pre-restore.dump" "${compose_ops[@]}" || cdx_warn "pre-restore database rollback failed"
    fi
    if [ "$had_active_env" -eq 1 ] && [ "${#stopped_services[@]}" -gt 0 ]; then
      cdx_warn "Restarting previously running services (${stopped_services[*]}) with untouched active env"
      "${compose_active[@]}" up -d --no-build --no-deps "${stopped_services[@]}" || cdx_warn "failed to restart services: ${stopped_services[*]}"
    fi
  fi
  rm -rf "$tmp"
  unset CENDORYX_BACKUP_PASSPHRASE CENDORYX_RECOVERY_PASSPHRASE 2>/dev/null || true
  exit "$rc"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
trap 'exit 129' HUP

if [ -n "$recovery_pack" ]; then
  cdx_check_secret_file_perms "$recovery_pack" "--recovery-pack"
  rec_tmp="$tmp/.rec-pass"
  if [ -n "$rec_pass_file" ]; then
    cdx_check_secret_file_perms "$rec_pass_file" "--recovery-passphrase-file"
    cp "$rec_pass_file" "$rec_tmp"
  elif [ -n "$rec_pass_fd" ]; then
    case "$rec_pass_fd" in ''|*[!0-9]*) cdx_die "invalid --recovery-passphrase-fd" ;; esac
    IFS= read -r -u "$rec_pass_fd" rpass || true
    printf '%s' "${rpass%$'\r'}" > "$rec_tmp"
  elif [ -n "${CENDORYX_RECOVERY_PASSPHRASE:-}" ]; then
    printf '%s' "$CENDORYX_RECOVERY_PASSPHRASE" > "$rec_tmp"
  else
    cdx_die "recovery pack requires --recovery-passphrase-file, --recovery-passphrase-fd, or CENDORYX_RECOVERY_PASSPHRASE"
  fi
  chmod 0600 "$rec_tmp"
fi

cdx_say "Validating License Server backup archive (read-only)"
case "$backup_file" in
  *.[zZ][iI][pP])
    [ "$use_local_env" -eq 1 ] || cdx_die "a dashboard .zip backup carries no env file; pass --use-local-env"
    command -v unzip >/dev/null || cdx_die "unzip is required to restore a dashboard .zip backup"
    # Only the dump is taken, to a fixed path: no archive entry name reaches the filesystem.
    unzip -p "$backup_file" db.dump > "$tmp/db.dump" || cdx_die "invalid backup archive: db.dump missing"
    ;;
  *)
    cdx_validate_tar_gz_entries "$backup_file"
    tar -C "$tmp" -xzf "$backup_file"
    ;;
esac

[ -s "$tmp/db.dump" ] || cdx_die "invalid backup archive: db.dump missing"
[ -f "$tmp/data.tar.gz" ] && cdx_validate_tar_gz_entries "$tmp/data.tar.gz"

if [ -f "$tmp/.env.license-server" ] && [ -f "$tmp/license-server.env.enc" ]; then
  cdx_die "ambiguous backup archive: contains both plaintext and encrypted env"
fi
if [ -f "$tmp/.env.license-server" ] || [ -f "$tmp/license-server.conf" ]; then
  cdx_die "refusing plaintext env/conf inside backup archive"
fi

if [ "$use_local_env" -eq 1 ]; then
  cdx_check_secret_file_perms "$env_file" "local env file"
  cp "$env_file" "$tmp/.env.restored"
else
  [ -f "$tmp/license-server.env.enc" ] || cdx_die "license-server.env.enc missing from backup archive"
  pass_tmp="$tmp/.pass"
  cdx_resolve_passphrase "decrypt license-server.env.enc" "$pass_file" "$pass_fd" "$pass_tmp" 0
  cdx_say "Decrypting license-server.env.enc via cendoryx-license-server"
  (
    export CENDORYX_BACKUP_PASSPHRASE
    CENDORYX_BACKUP_PASSPHRASE="$(cat "$pass_tmp")"
    docker run --rm -i -e CENDORYX_BACKUP_PASSPHRASE "$central_image" \
      cendoryx-license-server decrypt-bootstrap - - < "$tmp/license-server.env.enc" > "$tmp/.env.restored"
  )
  rm -f "$pass_tmp"
fi

chmod 0600 "$tmp/.env.restored"
cdx_require_env_keys "$tmp/.env.restored" \
  CENDORYX_CENTRAL_MASTER_KEY CENDORYX_CENTRAL_APP_DB_PASSWORD CENDORYX_CENTRAL_MIGRATOR_DB_PASSWORD \
  CENDORYX_CENTRAL_IMAGE CENDORYX_CENTRAL_MIGRATE_IMAGE
cdx_require_digest_ref "$(cdx_read_env_var "$tmp/.env.restored" "CENDORYX_CENTRAL_IMAGE")" "restored CENDORYX_CENTRAL_IMAGE"
cdx_require_digest_ref "$(cdx_read_env_var "$tmp/.env.restored" "CENDORYX_CENTRAL_MIGRATE_IMAGE")" "restored CENDORYX_CENTRAL_MIGRATE_IMAGE"

cdx_say "Verifying db.dump TOC (pg_restore -l)"
docker run --rm -i --entrypoint pg_restore "$POSTGRES_IMAGE" -l < "$tmp/db.dump" >/dev/null || cdx_die "corrupt db.dump: pg_restore -l failed"

if [ -z "$project_name" ]; then
  project_name="$(cdx_read_env_var "$tmp/.env.restored" "COMPOSE_PROJECT_NAME")"
fi
if [ -z "$project_name" ] && [ -f "$env_file" ]; then
  project_name="$(cdx_read_env_var "$env_file" "COMPOSE_PROJECT_NAME")"
fi

staged_dir="$tmp/staged"
mkdir -p "$staged_dir"
chmod 0700 "$staged_dir"
staged_env="$staged_dir/.env.license-server"
tr -d '\r' < "$tmp/.env.restored" > "$staged_env"
chmod 0600 "$staged_env"

compose_staging=(docker compose --env-file "$(cdx_host_path "$staged_env")" -f "$(cdx_host_path "$compose_file")")
if [ -n "$project_name" ]; then
  compose_staging+=(-p "$project_name")
fi

if [ -f "$env_file" ]; then
  had_active_env=1
  compose_active=(docker compose --env-file "$(cdx_host_path "$env_file")" -f "$(cdx_host_path "$compose_file")")
  if [ -n "$project_name" ]; then
    compose_active+=(-p "$project_name")
  fi
  compose_ops=("${compose_active[@]}")
else
  compose_ops=("${compose_staging[@]}")
fi

cdx_say "Ensuring postgres service is healthy"
"${compose_ops[@]}" up -d --no-build postgres
cdx_wait_pg_healthy "cendoryx_central" 30 2 "${compose_ops[@]}" || cdx_die "postgres did not become healthy"

cdx_say "Stopping central service"
if [ "$had_active_env" -eq 1 ]; then
  if [ -n "$("${compose_active[@]}" ps -q --status running central 2>/dev/null || true)" ]; then
    stopped_services+=(central)
  fi
  "${compose_active[@]}" stop central >/dev/null 2>&1 || true
fi
rollback_needed=1

cdx_say "Using staged env (active host env remains untouched)"
migrator_pw="$(cdx_read_env_var "$staged_env" "CENDORYX_CENTRAL_MIGRATOR_DB_PASSWORD")"
app_pw="$(cdx_read_env_var "$staged_env" "CENDORYX_CENTRAL_APP_DB_PASSWORD")"
[ -n "$migrator_pw" ] || cdx_die "CENDORYX_CENTRAL_MIGRATOR_DB_PASSWORD missing in staged env"
[ -n "$app_pw" ] || cdx_die "CENDORYX_CENTRAL_APP_DB_PASSWORD missing in staged env"

cdx_say "Verifying PostgreSQL TCP auth for cendoryx_migrator before destructive restore"
if ! cdx_verify_pg_tcp_auth "$POSTGRES_IMAGE" "cendoryx_migrator" "postgres" "$migrator_pw" "${compose_ops[@]}"; then
  cdx_die "TCP authentication failed for role 'cendoryx_migrator' with restored env credentials before DROP/CREATE DATABASE (existing pgdata volume likely has a different migrator password; use --use-local-env or reset central_pgdata for a clean restore)"
fi

if [ "$had_active_env" -eq 1 ] && cdx_pg_db_exists "cendoryx_central" "${compose_ops[@]}"; then
  cdx_say "Taking pre-restore safety snapshot of existing cendoryx_central database"
  cdx_pg_dump_to_file "cendoryx_central" "$tmp/pre-restore.dump" "${compose_ops[@]}"
  db_had_snapshot=1
fi

cdx_say "Restoring cendoryx_central database (pg_restore --clean --if-exists --exit-on-error)"
cdx_ensure_pg_runtime_role "cendoryx_license" "$app_pw" "${compose_ops[@]}"
db_mutated=1
cdx_pg_restore_dump "cendoryx_central" "$tmp/db.dump" "${compose_ops[@]}" || cdx_die "pg_restore failed"

cdx_say "Running migrate-central and syncing cendoryx_license role"
"${compose_staging[@]}" up --no-build --no-deps --force-recreate --exit-code-from migrate-central migrate-central

cdx_say "Verifying PostgreSQL TCP authentication with restored credentials"
cdx_verify_pg_tcp_auth "$POSTGRES_IMAGE" "cendoryx_migrator" "cendoryx_central" "$migrator_pw" "${compose_ops[@]}" || cdx_die "post-restore TCP auth failed for cendoryx_migrator"
cdx_verify_pg_tcp_auth "$POSTGRES_IMAGE" "cendoryx_license" "cendoryx_central" "$app_pw" "${compose_ops[@]}" || cdx_die "post-restore TCP auth failed for cendoryx_license"

cdx_say "Restoring central_data volume (preserving active releases/, excluding archive releases/ & setup-code.txt, owned 10001:10001)"
if [ -z "$("${compose_ops[@]}" ps -a -q central | head -1 || true)" ]; then
  "${compose_staging[@]}" up --no-start --no-build --no-deps central >/dev/null
fi
data_vol="$(cdx_resolve_service_volume "license-server" central /var/lib/cendoryx-license-server "${compose_ops[@]}")"

if [ -f "$tmp/data.tar.gz" ]; then
  cdx_restore_central_data_tar "$data_vol" "$central_image" "$tmp/data.tar.gz"
fi

if [ -n "$recovery_pack" ]; then
  cdx_say "Applying authority recovery pack"
  (
    export CENDORYX_RECOVERY_PASSPHRASE
    CENDORYX_RECOVERY_PASSPHRASE="$(cat "$tmp/.rec-pass")"
    "${compose_staging[@]}" run --rm -T --no-deps -e CENDORYX_RECOVERY_PASSPHRASE central \
      sh -c 'cat > /tmp/rec.json && pass_f=/tmp/rec.pass && printf "%s" "$CENDORYX_RECOVERY_PASSPHRASE" > "$pass_f" && chmod 0600 "$pass_f" && cendoryx-license-server restore-recovery-pack --file /tmp/rec.json --passphrase-file "$pass_f" --reset-unreadable-secrets && rm -f /tmp/rec.json "$pass_f"' \
      < "$recovery_pack"
  )
fi

cdx_say "Promoting staged env to active host path"
rollback_needed=0
if [ "$use_local_env" -eq 0 ]; then
  cdx_atomic_install_env "$staged_env" "$env_file"
fi

compose_final=(docker compose --env-file "$(cdx_host_path "$env_file")" -f "$(cdx_host_path "$compose_file")")
if [ -n "$project_name" ]; then
  compose_final+=(-p "$project_name")
fi

cdx_say "Starting central service"
"${compose_final[@]}" up -d --no-build --no-deps --force-recreate central

central_port="$(cdx_read_env_var "$env_file" "CENDORYX_CENTRAL_PORT")"
central_port="${central_port:-18800}"

cdx_say "Verifying License Server readiness (/readyz on 127.0.0.1:${central_port})"
cdx_wait_http_200 "http://127.0.0.1:${central_port}/readyz" 30 2 || cdx_die "central /readyz failed after restore"

cdx_say "License Server restore completed and verified"
