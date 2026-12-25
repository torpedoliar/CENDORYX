#!/usr/bin/env bash
# Runs inside the one-shot "migrate-central" service of compose.license-server.yml.
# 1. Applies server/migrations-central/*.sql in byte order inside cendoryx_deploy.applied_migration.
# 2. Creates least-privilege cendoryx_license role with CENDORYX_LICENSE_DB_PASSWORD.
# 3. Applies deploy/license-server-role.sql grants and re-syncs the role password.
set -euo pipefail
export LC_ALL=C
: "${CENDORYX_LICENSE_DB_PASSWORD:?CENDORYX_LICENSE_DB_PASSWORD is required}"

MIGRATIONS_DIR="${CENDORYX_MIGRATIONS_DIR:-/cendoryx/migrations-central}"
ROLE_SQL="${CENDORYX_LICENSE_ROLE_SQL:-/cendoryx/license-server-role.sql}"

psql_run() { psql -v ON_ERROR_STOP=1 -q "$@"; }

psql_run -c "CREATE SCHEMA IF NOT EXISTS cendoryx_deploy" \
  -c "CREATE TABLE IF NOT EXISTS cendoryx_deploy.applied_migration (name text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())" \
  -c "REVOKE ALL ON SCHEMA cendoryx_deploy FROM PUBLIC"

for f in "$MIGRATIONS_DIR"/*.sql; do
  name=$(basename "$f")
  done_already=$(psql -tA -v ON_ERROR_STOP=1 -v name="$name" <<'SQL'
SELECT count(*) FROM cendoryx_deploy.applied_migration WHERE name = :'name';
SQL
)
  if [ "$done_already" = "1" ]; then
    echo "skip  $name (already applied)"
    continue
  fi
  echo "apply $name"
  if grep -qiE '^[[:space:]]*BEGIN[[:space:]]*;' "$f"; then
    psql_run -f "$f"
    psql_run -v name="$name" <<'SQL'
INSERT INTO cendoryx_deploy.applied_migration (name) VALUES (:'name');
SQL
  else
    case "$name" in
      *[!A-Za-z0-9_.-]*) echo "refusing migration with an unexpected file name: $name" >&2; exit 1 ;;
    esac
    psql_run -1 -f "$f" \
      -c "INSERT INTO cendoryx_deploy.applied_migration (name) VALUES ('$name')"
  fi
done

# The password reaches psql through the environment (\set from printenv), never its argument list.
# A failing statement holds it: terse keeps psql from echoing the line, and panic keeps it out
# of the PostgreSQL server log (the migrator is the cluster superuser).
psql_run <<'SQL'
\set VERBOSITY terse
SET log_min_error_statement = panic;
\set license_password `printenv CENDORYX_LICENSE_DB_PASSWORD`
SELECT format('CREATE ROLE cendoryx_license LOGIN PASSWORD %L NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS NOINHERIT', :'license_password')
 WHERE NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'cendoryx_license')
\gexec
SQL
psql_run -f "$ROLE_SQL"
psql_run <<'SQL'
\set VERBOSITY terse
SET log_min_error_statement = panic;
\set license_password `printenv CENDORYX_LICENSE_DB_PASSWORD`
ALTER ROLE cendoryx_license PASSWORD :'license_password';
SQL
echo "license server migrations and runtime role are up to date"
