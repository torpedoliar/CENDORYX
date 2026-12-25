#!/usr/bin/env bash
# Runs inside the one-shot "migrate" service of compose.prod.yml (ADR 0027).
# 1. Applies every server/migrations/*.sql not yet recorded, in byte order, each once.
# 2. Creates cendoryx_app with the password from CENDORYX_APP_DB_PASSWORD (before
#    app-role.sql, so the dev password in that file is never set in production).
# 3. Applies server/dev/app-role.sql (idempotent grants), then re-sets the password so
#    changing CENDORYX_APP_DB_PASSWORD and re-running rotates it.
set -euo pipefail
export LC_ALL=C
: "${CENDORYX_APP_DB_PASSWORD:?CENDORYX_APP_DB_PASSWORD is required}"
# The compose service mounts the files under /cendoryx; the Linux installer passes its own
# package paths (pilot plan Task 7).
MIGRATIONS_DIR="${CENDORYX_MIGRATIONS_DIR:-/cendoryx/migrations}"
APP_ROLE_SQL="${CENDORYX_APP_ROLE_SQL:-/cendoryx/app-role.sql}"

psql_run() { psql -v ON_ERROR_STOP=1 -q "$@"; }
# For statements that hold a password: when one fails, terse keeps psql from echoing the line
# and panic keeps it out of the PostgreSQL server log (both callers connect as a superuser).
psql_secret() { { printf '%s\n' '\set VERBOSITY terse' 'SET log_min_error_statement = panic;'; cat; } | psql_run; }

# Bookkeeping lives in its own schema so the runtime role (USAGE on public only) never sees it.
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
    # The file carries its own BEGIN/COMMIT (0001-0025); recording it is a separate
    # statement. A crash between the two re-runs the file and fails loudly, never skips it.
    psql_run -f "$f"
    psql_run -v name="$name" <<'SQL'
INSERT INTO cendoryx_deploy.applied_migration (name) VALUES (:'name');
SQL
  else
    # No explicit transaction (0026 onward): -1 wraps the file AND its bookkeeping row in
    # one transaction, so a failing statement rolls the whole migration back instead of
    # leaving half of it applied and unrecorded.
    case "$name" in
      *[!A-Za-z0-9_.-]*) echo "refusing migration with an unexpected file name: $name" >&2; exit 1 ;;
    esac
    psql_run -1 -f "$f" \
      -c "INSERT INTO cendoryx_deploy.applied_migration (name) VALUES ('$name')"
  fi
done

# Passwords reach psql through the environment (\set from printenv), never its argument list.
psql_secret <<'SQL'
\set app_password `printenv CENDORYX_APP_DB_PASSWORD`
SELECT format('CREATE ROLE cendoryx_app LOGIN PASSWORD %L NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS NOINHERIT', :'app_password')
 WHERE NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'cendoryx_app')
\gexec
SQL
# In-app backup reads every table and sequence (pg_dump), including tenant tables behind RLS,
# while the runtime role deliberately cannot. A dedicated SELECT-only role with BYPASSRLS is
# the narrowest privilege that allows a full dump. Its password comes from the same env file
# as the other service passwords, so the API can be pointed at it.
: "${CENDORYX_BACKUP_DB_PASSWORD:?CENDORYX_BACKUP_DB_PASSWORD is required}"
psql_secret <<'SQL'
\set backup_password `printenv CENDORYX_BACKUP_DB_PASSWORD`
SELECT format('CREATE ROLE cendoryx_backup LOGIN PASSWORD %L NOSUPERUSER NOCREATEDB NOCREATEROLE BYPASSRLS', :'backup_password')
 WHERE NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'cendoryx_backup')
\gexec
SQL
psql_secret <<'SQL'
\set backup_password `printenv CENDORYX_BACKUP_DB_PASSWORD`
ALTER ROLE cendoryx_backup WITH LOGIN BYPASSRLS NOSUPERUSER NOCREATEDB NOCREATEROLE;
ALTER ROLE cendoryx_backup PASSWORD :'backup_password';
GRANT USAGE ON SCHEMA public TO cendoryx_backup;
GRANT SELECT ON ALL TABLES IN SCHEMA public TO cendoryx_backup;
GRANT SELECT ON ALL SEQUENCES IN SCHEMA public TO cendoryx_backup;
GRANT USAGE ON SCHEMA cendoryx_deploy TO cendoryx_backup;
GRANT SELECT ON ALL TABLES IN SCHEMA cendoryx_deploy TO cendoryx_backup;
GRANT SELECT ON ALL SEQUENCES IN SCHEMA cendoryx_deploy TO cendoryx_backup;
SQL
psql_run -f "$APP_ROLE_SQL"
psql_secret <<'SQL'
\set app_password `printenv CENDORYX_APP_DB_PASSWORD`
ALTER ROLE cendoryx_app PASSWORD :'app_password';
SQL
echo "migrations and runtime role are up to date"
