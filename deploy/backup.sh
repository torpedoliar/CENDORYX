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
echo "backup written: $out/$file ($(wc -c < "$out/$file") bytes)"
