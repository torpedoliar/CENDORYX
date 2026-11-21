#!/usr/bin/env bash
# Logical backup of the production database (ADR 0027).
#   deploy/backup.sh [output-dir]        default: deploy/backups
# Writes cendoryx-YYYYMMDD-HHMMSS.dump (pg_dump custom format, compressed).
#
# pg_dump runs as cendoryx_migrator (superuser), so FORCE ROW LEVEL SECURITY does not
# hide rows; a non-bypassing role would make pg_dump fail instead of dumping a subset.
#
# RESTORE (into an empty database; stop the API first):
#   docker compose -f deploy/compose.prod.yml stop api
#   docker compose -f deploy/compose.prod.yml cp ./cendoryx-XXXX.dump postgres:/tmp/restore.dump
#   docker compose -f deploy/compose.prod.yml exec -T postgres \
#     pg_restore -U cendoryx_migrator -d cendoryx --clean --if-exists --exit-on-error /tmp/restore.dump
#   docker compose -f deploy/compose.prod.yml run --rm migrate   # re-applies grants + app password
#   docker compose -f deploy/compose.prod.yml start api
# Roles are cluster-wide and not part of the dump; the migrate job recreates cendoryx_app.
#
# RESTORE the files archive (cendoryx-XXXX-files.tar.gz) BEFORE starting the stack:
#   mkdir restore && tar -xzf cendoryx-XXXX-files.tar.gz -C restore
#   cp -a restore/config/tls deploy/tls && cp restore/config/.env deploy/.env
#   docker compose -f deploy/compose.prod.yml up -d api
#   docker compose -f deploy/compose.prod.yml cp restore/apk/. api:/var/lib/cendoryx/apk
# Test a restore regularly: an untested backup is not a backup.
set -euo pipefail
# Git Bash on Windows would rewrite /tmp/... container paths into Windows paths.
export MSYS_NO_PATHCONV=1
here=$(cd "$(dirname "$0")" && pwd)
out=${1:-$here/backups}
mkdir -p "$out"
stamp=$(date -u +%Y%m%d-%H%M%S)
file=cendoryx-$stamp.dump
# compose interpolates required secrets even for exec, so pass the same env file the
# stack was started with (default deploy/.env). COMPOSE_PROJECT_NAME is honoured as usual.
env_file=${CENDORYX_ENV_FILE:-$here/.env}
compose=(docker compose --env-file "$env_file" -f "$here/compose.prod.yml")

# Dump inside the container and copy the file out, so no binary stream crosses a shell pipe.
"${compose[@]}" exec -T postgres pg_dump -U cendoryx_migrator -d cendoryx -Fc -f "/tmp/$file"
"${compose[@]}" cp "postgres:/tmp/$file" "$out/$file"
"${compose[@]}" exec -T postgres rm -f "/tmp/$file"
chmod 600 "$out/$file"
echo "backup written: $out/$file ($(wc -c < "$out/$file") bytes)"

# The database alone does not restore an installation. Without the device CA key no device
# can renew its certificate, without the Agent Server key every pinned agent refuses the new
# server, and without the APK volume app installs point at files that no longer exist.
# They go into a second archive next to the dump. It holds secrets (CA keys, .env passwords):
# keep it as tightly as the CA keys themselves (docs/runbooks/ca-backup-and-rotation.md).
files=cendoryx-$stamp-files.tar.gz
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
mkdir -p "$tmp/config"
[ -d "$here/tls" ] && cp -a "$here/tls" "$tmp/config/tls"
[ -f "$env_file" ] && cp "$env_file" "$tmp/config/.env"
# docker compose cp works on a stopped container too; the volume is mounted at the APK dir.
"${compose[@]}" cp api:/var/lib/cendoryx/apk "$tmp/apk"
(umask 077 && tar -czf "$out/$files" -C "$tmp" .)
echo "files written:  $out/$files ($(wc -c < "$out/$files") bytes; contains secrets)"
