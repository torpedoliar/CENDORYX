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
#
# Also takes a backup made from the dashboard (Settings -> Server -> Backup). That one has no
# .env: install the new server first, then its settings and MASTER_KEY are copied into the
# new server's env file. Map packages are never in a backup (run docker-install-maps).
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

if [ -z "$api_image" ] && [ -f "$env_file" ]; then
  api_image="$(cdx_read_env_var "$env_file" "CENDORYX_API_IMAGE")"
fi
[ -n "$api_image" ] || cdx_die "--api-image (or CENDORYX_API_IMAGE in env/existing .env) is required to run cendoryx-admin decrypt-bootstrap"
cdx_require_digest_ref "$api_image" "CENDORYX_API_IMAGE"

tmp="$(mktemp -d)"
chmod 0700 "$tmp"

rollback_needed=0
db_mutated=0
volumes_staged=0
data_vol=""
apk_vol=""
db_had_snapshot=0
had_active_env=0
stopped_services=()
compose_active=()
compose_staging=()
compose_ops=()

in_volume() {
  docker run --rm --user 0:0 -v "$1:/target" --entrypoint sh "$api_image" -c "$2"
}

cleanup() {
  local rc=$?
  if [ "$volumes_staged" -eq 1 ]; then
    for vol in "$data_vol" "$apk_vol"; do
      in_volume "$vol" 'rm -rf /target/.cdx-restore' || cdx_warn "could not remove .cdx-restore from volume $vol"
    done
  fi
  if [ "$rollback_needed" -eq 1 ]; then
    if [ "$db_mutated" -eq 1 ] && [ "$db_had_snapshot" -eq 1 ] && [ -f "$tmp/pre-restore.dump" ]; then
      cdx_warn "Restore failed before commit; rolling back PostgreSQL database"
      cdx_pg_restore_dump "cendoryx" "$tmp/pre-restore.dump" "${compose_ops[@]}" || cdx_warn "pre-restore database rollback failed"
    fi
    if [ "$had_active_env" -eq 1 ] && [ "${#stopped_services[@]}" -gt 0 ]; then
      cdx_warn "Restarting previously running services (${stopped_services[*]}) with untouched active env/tls"
      "${compose_active[@]}" up -d --no-build --no-deps "${stopped_services[@]}" || cdx_warn "failed to restart services: ${stopped_services[*]}"
    fi
  fi
  rm -rf "$tmp"
  unset CENDORYX_BACKUP_PASSPHRASE 2>/dev/null || true
  exit "$rc"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
trap 'exit 129' HUP

cdx_say "Validating backup archive structure (read-only)"
cdx_validate_tar_gz_entries "$backup_file"
cdx_require_free_space "$tmp" "$CDX_ARCHIVE_BYTES"
tar --numeric-owner -C "$tmp" -xzf "$backup_file"

[ -f "$tmp/db.dump" ] || cdx_die "invalid backup archive: db.dump missing"
dashboard_backup=0
if [ -f "$tmp/data.tar.gz" ] && [ ! -f "$tmp/cendoryx_data.tar.gz" ]; then
  dashboard_backup=1
  mv "$tmp/data.tar.gz" "$tmp/cendoryx_data.tar.gz"
  if [ -f "$tmp/apk.tar.gz" ]; then mv "$tmp/apk.tar.gz" "$tmp/cendoryx_apk.tar.gz"; fi
fi
data_bytes=0
apk_bytes=0
if [ -f "$tmp/cendoryx_data.tar.gz" ]; then
  cdx_validate_tar_gz_entries "$tmp/cendoryx_data.tar.gz"
  data_bytes=$CDX_ARCHIVE_BYTES
fi
if [ -f "$tmp/cendoryx_apk.tar.gz" ]; then
  cdx_validate_tar_gz_entries "$tmp/cendoryx_apk.tar.gz"
  apk_bytes=$CDX_ARCHIVE_BYTES
fi

if [ -f "$tmp/.env" ] && [ -f "$tmp/.env.enc" ]; then
  cdx_die "ambiguous backup archive: contains both plaintext .env and .env.enc"
fi
if [ -f "$tmp/.env" ]; then
  cdx_die "refusing plaintext .env inside backup archive; encrypted .env.enc is required"
fi
if [ -f "$tmp/tls.tar.gz" ]; then
  cdx_die "refusing plaintext tls.tar.gz inside backup archive; encrypted tls.tar.gz.enc is required"
fi

pass_tmp="$tmp/.pass"
if [ "$use_local_env" -eq 1 ]; then
  cdx_check_secret_file_perms "$env_file" "local env file"
  cp "$env_file" "$tmp/.env.restored"
elif [ "$dashboard_backup" -eq 1 ]; then
  [ -f "$env_file" ] || cdx_die "a dashboard backup needs the env file of the installed server: $env_file"
  cdx_check_secret_file_perms "$env_file" "local env file"
  if [ -f "$tmp/cendoryx.conf.enc" ]; then
    cdx_resolve_passphrase "decrypt backup (cendoryx.conf.enc)" "$pass_file" "$pass_fd" "$pass_tmp" 0
    cdx_say "Decrypting cendoryx.conf.enc via cendoryx-admin"
    (
      export CENDORYX_BACKUP_PASSPHRASE
      CENDORYX_BACKUP_PASSPHRASE="$(cat "$pass_tmp")"
      docker run --rm -i -e CENDORYX_BACKUP_PASSPHRASE "$api_image" \
        cendoryx-admin decrypt-bootstrap - - < "$tmp/cendoryx.conf.enc" > "$tmp/cendoryx.conf"
    )
  fi
  [ -f "$tmp/cendoryx.conf" ] && [ -n "$(cdx_read_env_var "$tmp/cendoryx.conf" CENDORYX_MASTER_KEY)" ] ||
    cdx_die "this backup has no MASTER_KEY (made without a backup passphrase, or by an older version); use --use-local-env with the original server's env file"
  # Only these settings of the backup replace the new server's: never a database URL, data
  # directory or listen address of the source (envBootstrapKeys in server/internal/backup).
  dashboard_keys="
    CENDORYX_MASTER_KEY CENDORYX_ALLOWED_ORIGINS CENDORYX_TRUSTED_PROXIES CENDORYX_TRUST_PROXY
    CENDORYX_COOKIE_SECURE CENDORYX_SESSION_HOURS CENDORYX_AGENT_PUBLIC_URL CENDORYX_AGENT_SPKI_PINS
    CENDORYX_AGENT_APK_URL CENDORYX_AGENT_APK_SIGNATURE_CHECKSUM CENDORYX_AGENT_REQUIRE_MTLS
    CENDORYX_ATTESTATION_ROOTS CENDORYX_LICENSE_PUBLIC_KEY CENDORYX_LICENSE_REJECT_V1
    CENDORYX_LICENSE_STRICT_UNLICENSED CENDORYX_MAP_PUBLIC_KEY CENDORYX_ALERT_EMAIL_TO CENDORYX_SMTP_ADDR
    CENDORYX_SMTP_FROM CENDORYX_SMTP_USER CENDORYX_SMTP_PASS CENDORYX_ALERT_TELEGRAM_CHAT_ID
    CENDORYX_TELEGRAM_BOT_TOKEN
  "
  for key in $dashboard_keys; do
    value="$(cdx_read_env_var "$tmp/cendoryx.conf" "$key")"
    [ -n "$value" ] || continue
    printf '%s=%s\n' "$key" "$(cdx_env_quote "$value")"
  done > "$tmp/.env.overrides"
  awk -F= 'NR == FNR { drop[$1] = 1; next } !($1 in drop)' "$tmp/.env.overrides" "$env_file" > "$tmp/.env.restored"
  printf '\n' >> "$tmp/.env.restored"
  cat "$tmp/.env.overrides" >> "$tmp/.env.restored"
else
  [ -f "$tmp/.env.enc" ] || cdx_die "encrypted .env.enc missing from backup archive (pass --use-local-env to keep local $env_file)"
  cdx_resolve_passphrase "decrypt backup (.env.enc)" "$pass_file" "$pass_fd" "$pass_tmp" 0
  cdx_say "Decrypting .env.enc via cendoryx-admin"
  (
    export CENDORYX_BACKUP_PASSPHRASE
    CENDORYX_BACKUP_PASSPHRASE="$(cat "$pass_tmp")"
    docker run --rm -i -e CENDORYX_BACKUP_PASSPHRASE "$api_image" \
      cendoryx-admin decrypt-bootstrap - - < "$tmp/.env.enc" > "$tmp/.env.restored"
  )
fi

if [ -f "$tmp/tls.tar.gz.enc" ]; then
  if [ ! -f "$pass_tmp" ]; then
    cdx_resolve_passphrase "decrypt backup (tls.tar.gz.enc)" "$pass_file" "$pass_fd" "$pass_tmp" 0
  fi
  cdx_say "Decrypting tls.tar.gz.enc via cendoryx-admin"
  (
    export CENDORYX_BACKUP_PASSPHRASE
    CENDORYX_BACKUP_PASSPHRASE="$(cat "$pass_tmp")"
    docker run --rm -i -e CENDORYX_BACKUP_PASSPHRASE "$api_image" \
      cendoryx-admin decrypt-bootstrap - - < "$tmp/tls.tar.gz.enc" > "$tmp/tls.decrypted.tar.gz"
  )
  cdx_validate_tar_gz_entries "$tmp/tls.decrypted.tar.gz"
fi
rm -f "$pass_tmp"

chmod 0600 "$tmp/.env.restored"
cdx_require_env_keys "$tmp/.env.restored" \
  CENDORYX_MASTER_KEY CENDORYX_APP_DB_PASSWORD CENDORYX_MIGRATOR_DB_PASSWORD \
  CENDORYX_API_IMAGE CENDORYX_WEB_IMAGE CENDORYX_MIGRATE_IMAGE
cdx_require_digest_ref "$(cdx_read_env_var "$tmp/.env.restored" "CENDORYX_API_IMAGE")" "restored CENDORYX_API_IMAGE"
cdx_require_digest_ref "$(cdx_read_env_var "$tmp/.env.restored" "CENDORYX_WEB_IMAGE")" "restored CENDORYX_WEB_IMAGE"
cdx_require_digest_ref "$(cdx_read_env_var "$tmp/.env.restored" "CENDORYX_MIGRATE_IMAGE")" "restored CENDORYX_MIGRATE_IMAGE"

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
staged_env="$staged_dir/.env"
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
cdx_wait_pg_healthy "cendoryx" 30 2 "${compose_ops[@]}" || cdx_die "postgres did not become healthy"

cdx_say "Stopping api and web services"
if [ "$had_active_env" -eq 1 ]; then
  for svc in api web; do
    if [ -n "$("${compose_active[@]}" ps -q --status running "$svc" 2>/dev/null || true)" ]; then
      stopped_services+=("$svc")
    fi
  done
  "${compose_active[@]}" stop api web >/dev/null 2>&1 || true
fi
rollback_needed=1

cdx_say "Preparing staged env and TLS (active host env/tls remain untouched)"
staged_tls=""
if [ -f "$tmp/tls.decrypted.tar.gz" ]; then
  staged_tls="$staged_dir/tls"
  mkdir -p "$staged_tls"
  tar -C "$staged_tls" -xzf "$tmp/tls.decrypted.tar.gz"
fi

migrator_pw="$(cdx_read_env_var "$staged_env" "CENDORYX_MIGRATOR_DB_PASSWORD")"
app_pw="$(cdx_read_env_var "$staged_env" "CENDORYX_APP_DB_PASSWORD")"
[ -n "$migrator_pw" ] || cdx_die "CENDORYX_MIGRATOR_DB_PASSWORD missing in staged env"
[ -n "$app_pw" ] || cdx_die "CENDORYX_APP_DB_PASSWORD missing in staged env"

cdx_say "Verifying PostgreSQL TCP auth for cendoryx_migrator before destructive restore"
if ! cdx_verify_pg_tcp_auth "$POSTGRES_IMAGE" "cendoryx_migrator" "postgres" "$migrator_pw" "${compose_ops[@]}"; then
  cdx_die "TCP authentication failed for role 'cendoryx_migrator' with restored env credentials before DROP/CREATE DATABASE (existing pgdata volume likely has a different migrator password; use --use-local-env or reset pgdata for a clean restore)"
fi

if [ "$had_active_env" -eq 1 ] && cdx_pg_db_exists "cendoryx" "${compose_ops[@]}"; then
  cdx_say "Taking pre-restore safety snapshot of existing cendoryx database"
  cdx_pg_dump_to_file "cendoryx" "$tmp/pre-restore.dump" "${compose_ops[@]}"
  db_had_snapshot=1
fi

cdx_say "Extracting volume archives next to the current data (nothing is replaced yet)"
if [ -z "$("${compose_ops[@]}" ps -a -q api | head -1 || true)" ]; then
  "${compose_staging[@]}" up --no-start --no-build --no-deps api web >/dev/null
fi
data_vol="$(cdx_resolve_service_volume "mdm" api /var/lib/cendoryx/data "${compose_ops[@]}")"
apk_vol="$(cdx_resolve_service_volume "mdm" api /var/lib/cendoryx/apk "${compose_ops[@]}")"
volumes_staged=1
# stage_volume <volume> <archive> <extracted bytes>
stage_volume() {
  docker run --rm -i --user 0:0 -e "NEED_KB=$(($3 / 1024 + 10240))" -v "$1:/target" --entrypoint sh "$api_image" -c 'set -e
    rm -rf /target/.cdx-restore
    free_kb=$(df -Pk /target | tail -1 | tr -s " " | cut -d " " -f 4)
    if [ "$free_kb" -lt "$NEED_KB" ]; then
      echo "not enough free space on the volume: need $NEED_KB KiB, have $free_kb KiB" >&2
      exit 1
    fi
    mkdir /target/.cdx-restore
    tar -C /target/.cdx-restore -xzf -' < "$2" ||
    cdx_die "could not extract $(basename "$2"); the current data was not touched"
}
if [ -f "$tmp/cendoryx_data.tar.gz" ]; then
  stage_volume "$data_vol" "$tmp/cendoryx_data.tar.gz" "$data_bytes"
fi
if [ -f "$tmp/cendoryx_apk.tar.gz" ]; then
  stage_volume "$apk_vol" "$tmp/cendoryx_apk.tar.gz" "$apk_bytes"
elif [ "$dashboard_backup" -eq 1 ]; then
  # A native install keeps its APK catalog inside the data directory; Docker has a volume.
  docker run --rm --user 0:0 -v "${data_vol}:/data" -v "${apk_vol}:/apk" --entrypoint sh "$api_image" -c 'set -e
    [ -d /data/.cdx-restore/apk ] || { echo "warning: this backup holds no APK catalog (older version): upload the APKs again" >&2; exit 0; }
    rm -rf /apk/.cdx-restore
    mkdir /apk/.cdx-restore
    cp -a /data/.cdx-restore/apk/. /apk/.cdx-restore/
    rm -rf /data/.cdx-restore/apk' || cdx_die "could not move the APK catalog; the current data was not touched"
fi

cdx_say "Restoring PostgreSQL database (pg_restore --clean --if-exists --exit-on-error)"
cdx_ensure_pg_runtime_role "cendoryx_app" "$app_pw" "${compose_ops[@]}"
# A stack that never ran migrate has no backup role for the dump's grants; migrate (below)
# sets its real attributes and password.
cdx_ensure_pg_runtime_role "cendoryx_backup" "$app_pw" "${compose_ops[@]}"
db_mutated=1
cdx_pg_restore_dump "cendoryx" "$tmp/db.dump" "${compose_ops[@]}" || cdx_die "pg_restore failed"

cdx_say "Running database migrations and syncing runtime role"
"${compose_staging[@]}" up --no-build --no-deps --force-recreate --exit-code-from migrate migrate

cdx_say "Verifying PostgreSQL TCP authentication with restored credentials"
cdx_verify_pg_tcp_auth "$POSTGRES_IMAGE" "cendoryx_migrator" "cendoryx" "$migrator_pw" "${compose_ops[@]}" || cdx_die "post-restore TCP auth failed for cendoryx_migrator"
cdx_verify_pg_tcp_auth "$POSTGRES_IMAGE" "cendoryx_app" "cendoryx" "$app_pw" "${compose_ops[@]}" || cdx_die "post-restore TCP auth failed for cendoryx_app"

cdx_say "Restoring cendoryx_data and cendoryx_apk volumes (ownership 10001:10001)"
# Both archives are fully extracted already: only now is the old content replaced. Backup
# archives kept on the data volume stay.
volumes_staged=0
for vol in "$data_vol" "$apk_vol"; do
  in_volume "$vol" 'set -e
    [ -d /target/.cdx-restore ] || exit 0
    find /target -mindepth 1 -maxdepth 1 ! -name .cdx-restore ! -name backups -exec rm -rf {} +
    find /target/.cdx-restore -mindepth 1 -maxdepth 1 ! -name backups -exec mv {} /target/ \;
    rm -rf /target/.cdx-restore
    rm -f /target/setup-code.txt
    chown -R 10001:10001 /target'
done

cdx_say "Promoting staged env and TLS to active host paths"
rollback_needed=0
if [ "$use_local_env" -eq 0 ]; then
  cdx_atomic_install_env "$staged_env" "$env_file"
fi
if [ -n "$staged_tls" ] && [ -d "$staged_tls" ]; then
  tls_dir="$(dirname "$compose_file")/tls"
  cdx_atomic_install_dir "$staged_tls" "$tls_dir"
fi

compose_final=(docker compose --env-file "$(cdx_host_path "$env_file")" -f "$(cdx_host_path "$compose_file")")
if [ -n "$project_name" ]; then
  compose_final+=(-p "$project_name")
fi

cdx_say "Starting api and web services"
"${compose_final[@]}" up -d --no-build --no-deps --force-recreate api web

api_port="$(cdx_read_env_var "$env_file" "CENDORYX_API_PORT")"
web_port="$(cdx_read_env_var "$env_file" "CENDORYX_WEB_PORT")"
api_port="${api_port:-8080}"
web_port="${web_port:-8902}"

cdx_say "Verifying readiness (/readyz on 127.0.0.1:${api_port} and web proxy on 127.0.0.1:${web_port})"
cdx_wait_http_200 "http://127.0.0.1:${api_port}/readyz" 30 2 || cdx_die "api /readyz failed after restore"
cdx_wait_http_200 "http://127.0.0.1:${web_port}/nginx-health" 20 1 || cdx_die "web /nginx-health failed after restore"

cdx_say "Restore completed and verified"
cdx_say "Map packages are not part of a backup: on a new server run docker-install-maps.sh"
