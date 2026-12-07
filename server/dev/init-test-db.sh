#!/usr/bin/env bash
# Creates and prepares the ISOLATED integration-test database (cendoryx_test) so the store
# tests stop littering the dev database with LOOP-... fixtures. Idempotent: an existing
# cendoryx_test is reused as-is (migrations are append-only; the app role file is convergent).
#
#   dev/init-test-db.sh
#
# psql runs inside the docker-compose Postgres when the host has no psql (Windows). CI calls
# this script and points CENDORYX_TEST_* at cendoryx_test; locally, run it once and export
# the same URLs (see server/README.md).
set -euo pipefail
cd "$(dirname "$0")/.."   # server/

PGUSER="${PGUSER:-cendoryx_migrator}"
PGPASSWORD="${PGPASSWORD:-local-development-only}"
PGHOST="${PGHOST:-127.0.0.1}"
PGPORT="${PGPORT:-5432}"

export LC_ALL=C
if command -v psql >/dev/null 2>&1; then
  psql_run() { psql -v ON_ERROR_STOP=1 "$@"; }
else
  COMPOSE="docker compose -f docker-compose.yml"
  psql_run() { $COMPOSE exec -T -e PGPASSWORD="$PGPASSWORD" postgres psql -v ON_ERROR_STOP=1 -U "$PGUSER" "$@"; }
fi

# Recreate from scratch every run: migrations are append-only and not idempotent, so a
# fresh database is the only convergent state for a disposable TEST database.
if command -v psql >/dev/null 2>&1; then
  PGPASSWORD="$PGPASSWORD" psql -h "$PGHOST" -p "$PGPORT" -U "$PGUSER" -d postgres -q     -c "DROP DATABASE IF EXISTS cendoryx_test WITH (FORCE)" -c "CREATE DATABASE cendoryx_test"
else
  $COMPOSE exec -T -e PGPASSWORD="$PGPASSWORD" postgres psql -U "$PGUSER" -d postgres -q     -c "DROP DATABASE IF EXISTS cendoryx_test WITH (FORCE)" -c "CREATE DATABASE cendoryx_test"
fi
echo "recreated cendoryx_test"
# The SQL files live on the host while psql may run inside the container: pipe stdin.
for f in migrations/*.sql; do
  psql_run -q -d cendoryx_test < "$f"
done
psql_run -q -d cendoryx_test < dev/app-role.sql
CENDORYX_DATABASE_URL="postgres://${PGUSER}:${PGPASSWORD}@${PGHOST}:${PGPORT}/cendoryx_test?sslmode=disable" \
  go run ./cmd/seed
echo "cendoryx_test ready"

# Prepare isolated License Server test database (cendoryx_central_test) and provision
# cendoryx_license before applying deploy/license-server-role.sql.
LICENSE_DB_PASSWORD="${CENDORYX_LICENSE_DB_PASSWORD:-local-development-only}"
if command -v psql >/dev/null 2>&1; then
  PGPASSWORD="$PGPASSWORD" psql -h "$PGHOST" -p "$PGPORT" -U "$PGUSER" -d postgres -q \
    -c "DROP DATABASE IF EXISTS cendoryx_central_test WITH (FORCE)" -c "CREATE DATABASE cendoryx_central_test"
  PGPASSWORD="$PGPASSWORD" psql -h "$PGHOST" -p "$PGPORT" -U "$PGUSER" -d postgres -q -v pw="$LICENSE_DB_PASSWORD" <<'SQL'
SELECT format('CREATE ROLE cendoryx_license LOGIN PASSWORD %L NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS NOINHERIT', :'pw')
WHERE NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'cendoryx_license')
\gexec
SQL
else
  $COMPOSE exec -T -e PGPASSWORD="$PGPASSWORD" postgres psql -U "$PGUSER" -d postgres -q \
    -c "DROP DATABASE IF EXISTS cendoryx_central_test WITH (FORCE)" -c "CREATE DATABASE cendoryx_central_test"
  $COMPOSE exec -T -e PGPASSWORD="$PGPASSWORD" postgres psql -U "$PGUSER" -d postgres -q -v pw="$LICENSE_DB_PASSWORD" <<'SQL'
SELECT format('CREATE ROLE cendoryx_license LOGIN PASSWORD %L NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS NOINHERIT', :'pw')
WHERE NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'cendoryx_license')
\gexec
SQL
fi
for f in migrations-central/*.sql; do
  psql_run -q -d cendoryx_central_test < "$f"
done
if [ -f ../deploy/license-server-role.sql ]; then
  psql_run -q -d cendoryx_central_test < ../deploy/license-server-role.sql
fi
echo "cendoryx_central_test ready"
